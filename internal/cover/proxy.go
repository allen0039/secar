package cover

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/covermeta"
	"mgb-light/internal/fetch"
)

const (
	// MaxCoverBytes bounds one proxied cover response. Covers are decoded in
	// memory to validate their dimensions, so this is a hard ceiling.
	MaxCoverBytes int64 = 12 << 20
	// MaxCoverPixels rejects decompression bombs while still allowing a large
	// 4K still.
	MaxCoverPixels = 40_000_000
	// DefaultCoverTimeout is the wall-clock allowance for one upstream fetch.
	DefaultCoverTimeout = 20 * time.Second
	// CoverConcurrency limits simultaneous upstream cover downloads.
	CoverConcurrency = 4
)

// HeaderFunc builds the request headers for one candidate. It receives the
// source id, the recorded page referer and the upstream image URL so the app
// can decide which same-site credentials are allowed.
type HeaderFunc func(source, referer, rawURL string) map[string]string

type Proxy struct {
	Fetcher     Fetcher
	Cache       *MediaCache
	Headers     HeaderFunc
	Timeout     time.Duration
	Concurrency int
	MaxBytes    int64
	MaxPixels   int
	// AllowPrivate disables the public-address guard. It exists for tests and
	// for deployments that intentionally proxy a LAN-hosted image server; the
	// shipped configuration leaves it false.
	AllowPrivate bool

	initOnce sync.Once
	slots    chan struct{}
	failMu   sync.Mutex
	failures map[string]failureEntry
}

type failureEntry struct {
	at  time.Time
	err string
}

// FetchResult is one cover image ready to be written to the response.
type FetchResult struct {
	Data        []byte
	ContentType string
	Width       int
	Height      int
	FromCache   bool
}

func (p *Proxy) init() {
	p.initOnce.Do(func() {
		if p.Concurrency <= 0 {
			p.Concurrency = CoverConcurrency
		}
		if p.MaxBytes <= 0 {
			p.MaxBytes = MaxCoverBytes
		}
		if p.MaxPixels <= 0 {
			p.MaxPixels = MaxCoverPixels
		}
		if p.Timeout <= 0 {
			p.Timeout = DefaultCoverTimeout
		}
		if p.Cache == nil {
			p.Cache = NewMediaCache("")
		}
		p.slots = make(chan struct{}, p.Concurrency)
		p.failures = map[string]failureEntry{}
	})
}

// Fetch returns a validated image for one registered candidate. Cached bytes
// are returned without any network access; otherwise the bounded upstream
// request runs through the shared controlled fetcher.
func (p *Proxy) Fetch(ctx context.Context, movieID, candidateID, source, rawURL, referer string) (FetchResult, error) {
	p.init()
	if strings.TrimSpace(movieID) == "" || strings.TrimSpace(candidateID) == "" {
		return FetchResult{}, errors.New("cover candidate identity is required")
	}
	if data, meta, ok := p.Cache.Get(movieID, candidateID); ok {
		return FetchResult{
			Data: data, ContentType: meta.ContentType,
			Width: meta.Width, Height: meta.Height, FromCache: true,
		}, nil
	}
	if strings.TrimSpace(rawURL) == "" {
		return FetchResult{}, errors.New("cover candidate URL is missing")
	}
	if p.Fetcher == nil {
		return FetchResult{}, errors.New("cover fetcher is unavailable")
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return FetchResult{}, ctx.Err()
	}
	requestCtx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	headers := map[string]string{
		// Only advertise formats that DecodeConfig can validate here. Offering
		// webp/avif first would let an upstream answer with a format this build
		// cannot decode, turning a usable cover into a failure.
		"Accept":     "image/jpeg,image/png,image/gif",
		"User-Agent": coverUserAgent,
	}
	if p.Headers != nil {
		for key, value := range p.Headers(source, referer, rawURL) {
			if strings.TrimSpace(value) != "" {
				headers[key] = value
			}
		}
	}
	response, err := p.Fetcher.Get(requestCtx, fetch.Request{
		SourceID:        "cover",
		URL:             rawURL,
		Headers:         headers,
		Purpose:         "movie_cover",
		NoCache:         true,
		NoSolver:        true,
		ProtectRedirect: true,
		URLGuard:        URLGuard(p.AllowPrivate),
	})
	if err != nil {
		p.recordFailure(movieID, candidateID, err.Error())
		return FetchResult{}, err
	}
	if response == nil || response.Status < 200 || response.Status >= 300 || len(response.Body) == 0 {
		p.recordFailure(movieID, candidateID, "upstream cover unavailable")
		return FetchResult{}, errors.New("upstream cover unavailable")
	}
	if int64(len(response.Body)) > p.MaxBytes {
		p.recordFailure(movieID, candidateID, "cover exceeds the size limit")
		return FetchResult{}, errors.New("cover exceeds the size limit")
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]))
	if contentType == "" {
		contentType = strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(response.Body), ";")[0]))
	}
	if !strings.HasPrefix(contentType, "image/") {
		p.recordFailure(movieID, candidateID, "source returned a non-image response")
		return FetchResult{}, errors.New("source returned a non-image response")
	}
	config, format, decodeErr := image.DecodeConfig(bytes.NewReader(response.Body))
	if decodeErr != nil || config.Width <= 0 || config.Height <= 0 {
		p.recordFailure(movieID, candidateID, "cover image cannot be decoded")
		return FetchResult{}, errors.New("cover image cannot be decoded")
	}
	if int64(config.Width)*int64(config.Height) > int64(p.MaxPixels) {
		p.recordFailure(movieID, candidateID, "cover image is too large")
		return FetchResult{}, errors.New("cover image is too large")
	}
	normalized := imageContentType(format)
	if normalized == "" {
		p.recordFailure(movieID, candidateID, "unsupported cover image format")
		return FetchResult{}, errors.New("unsupported cover image format")
	}
	meta, putErr := p.Cache.Put(movieID, candidateID, normalized, config.Width, config.Height, response.Body)
	if putErr != nil {
		return FetchResult{}, putErr
	}
	p.clearFailure(movieID, candidateID)
	return FetchResult{
		Data: response.Body, ContentType: meta.ContentType,
		Width: meta.Width, Height: meta.Height,
	}, nil
}

// Status reports what the proxy knows without contacting upstream. ready means
// a validated copy is cached; failed means the most recent attempt failed
// recently; everything else is unknown until it is requested.
func (p *Proxy) Status(movieID, candidateID string) (string, CacheMeta) {
	p.init()
	if _, meta, ok := p.Cache.Get(movieID, candidateID); ok {
		return "ready", meta
	}
	p.failMu.Lock()
	defer p.failMu.Unlock()
	if item, ok := p.failures[coverKey(movieID, candidateID)]; ok && time.Since(item.at) < 5*time.Minute {
		return "failed", CacheMeta{}
	}
	return "unknown", CacheMeta{}
}

func (p *Proxy) recordFailure(movieID, candidateID, message string) {
	p.init()
	p.failMu.Lock()
	p.failures[coverKey(movieID, candidateID)] = failureEntry{at: time.Now(), err: message}
	if len(p.failures) > 2048 {
		cutoff := time.Now().Add(-5 * time.Minute)
		for key, item := range p.failures {
			if item.at.Before(cutoff) {
				delete(p.failures, key)
			}
		}
	}
	p.failMu.Unlock()
}

func (p *Proxy) clearFailure(movieID, candidateID string) {
	p.failMu.Lock()
	delete(p.failures, coverKey(movieID, candidateID))
	p.failMu.Unlock()
}

func coverKey(movieID, candidateID string) string { return movieID + "\x00" + candidateID }

// ValidateCoverURL is a cheap syntactic check used before a candidate is
// registered. Network-level public-address checks run on every fetch and every
// redirect hop.
func ValidateCoverURL(rawURL string) error { return covermeta.ValidateCoverURL(rawURL) }

func imageContentType(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "gif":
		return "image/gif"
	default:
		return ""
	}
}

const coverUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// SourceTier is the automatic-selection precedence: AVFan first, then an
// enabled JavDB, then imported or collected covers, then legacy records whose
// source cannot be traced.
func SourceTier(source string) int { return covermeta.SourceTier(source) }

// SourceLabel is the short operator-facing source name.
func SourceLabel(source string) string { return covermeta.SourceLabel(source) }

// CandidateID is stable for source+URL. A changed URL therefore creates a new
// candidate and a new cache key.
func CandidateID(source, rawURL string) string { return covermeta.CandidateID(source, rawURL) }
