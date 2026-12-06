package cover

import (
	"context"
	"errors"
	"net/http"
	"sort"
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
	// CoverConcurrency limits simultaneous upstream cover downloads. The fetch
	// layer also has a per-source limiter; the cover source is configured with
	// the same budget so this is the effective limit rather than a second queue.
	// Keep this deliberately low: cover images come from a third-party CDN and
	// a burst of browser requests must not turn into a burst against that host.
	CoverConcurrency = 3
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
	// Lookup optionally replaces the system resolver for cover target checks and
	// for the concrete address bound to a verified proxy tunnel. It is nil by
	// default; deployment configuration can select a fixed HTTPS DoH resolver for
	// the cover route only (see ProxyDNSResolver).
	Lookup IPLookup

	initOnce sync.Once
	slots    chan struct{}
	failMu   sync.Mutex
	failures map[string]failureEntry

	inflightMu sync.Mutex
	inflight   map[string]*inflightCall
}

// inflightCall coalesces concurrent requests for the same candidate. Covers
// are commonly requested by a list card, a poster and a preview at once; they
// must share one upstream download instead of racing each other.
type inflightCall struct {
	done   chan struct{}
	result FetchResult
	err    error
}

// maxFailureEntries is a hard cap. The old opportunistic cleanup only removed
// entries older than five minutes, so a burst of failures inside that window
// could still grow the map without limit.
const maxFailureEntries = 2048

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
		p.inflight = map[string]*inflightCall{}
	})
}

// Fetch returns a validated image for one registered candidate. Cached bytes
// are returned without any network access; otherwise one bounded upstream
// request is shared by every concurrent caller for the same candidate.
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
	// The timeout covers waiting for a download slot as well as the upstream
	// request, so a queued candidate cannot outlive the caller's budget.
	requestCtx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	key := coverKey(movieID, candidateID)
	p.inflightMu.Lock()
	if call := p.inflight[key]; call != nil {
		p.inflightMu.Unlock()
		select {
		case <-call.done:
			return call.result, call.err
		case <-requestCtx.Done():
			return FetchResult{}, requestCtx.Err()
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	p.inflight[key] = call
	p.inflightMu.Unlock()
	result, err := p.fetchUpstream(requestCtx, movieID, candidateID, source, rawURL, referer)
	call.result, call.err = result, err
	// Publish the result before removing the entry: a caller that arrives in this
	// window joins the finished call and gets the validated image instead of
	// starting a second upstream download.
	close(call.done)
	p.inflightMu.Lock()
	delete(p.inflight, key)
	p.inflightMu.Unlock()
	return result, err
}

func (p *Proxy) fetchUpstream(ctx context.Context, movieID, candidateID, source, rawURL, referer string) (FetchResult, error) {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return FetchResult{}, ctx.Err()
	}
	headers := map[string]string{
		// WebP is accepted and its header parsed locally; the console renders
		// the original bytes, so a legacy WebP cover is not turned into a
		// missing image by the proxy switch.
		"Accept":     "image/jpeg,image/png,image/gif,image/webp",
		"User-Agent": coverUserAgent,
	}
	if p.Headers != nil {
		for key, value := range p.Headers(source, referer, rawURL) {
			if strings.TrimSpace(value) != "" {
				headers[key] = value
			}
		}
	}
	response, err := p.Fetcher.Get(ctx, fetch.Request{
		SourceID:        "cover",
		URL:             rawURL,
		Headers:         headers,
		Purpose:         "movie_cover",
		NoCache:         true,
		NoSolver:        true,
		ProtectRedirect: true,
		URLGuard:        URLGuardWithLookup(p.AllowPrivate, p.Lookup),
		DialGuard:       GuardDialWithLookup(p.AllowPrivate, p.Lookup),
		// A configured HTTP(S) proxy is used through a CONNECT tunnel to the
		// concrete address the guard approved. The proxy never resolves the image
		// hostname, TLS still verifies the original host, and every redirect hop is
		// checked and dialed through the same rule.
		VerifiedProxyTunnel: true,
		// Cookies are only sent to an explicitly allowed HTTPS origin. Keep them
		// off a proxied route as well: even a tunnel to the validated address can
		// be observed by the proxy when the target scheme is plaintext.
		StripCredentialsOnProxy: true,
		MaxBodyBytes:            p.MaxBytes,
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
	format, width, height, decodeErr := decodeImageConfig(response.Body)
	if decodeErr != nil || width <= 0 || height <= 0 {
		p.recordFailure(movieID, candidateID, "cover image cannot be decoded")
		return FetchResult{}, errors.New("cover image cannot be decoded")
	}
	if int64(width)*int64(height) > int64(p.MaxPixels) {
		p.recordFailure(movieID, candidateID, "cover image is too large")
		return FetchResult{}, errors.New("cover image is too large")
	}
	normalized := imageContentType(format)
	if normalized == "" {
		p.recordFailure(movieID, candidateID, "unsupported cover image format")
		return FetchResult{}, errors.New("unsupported cover image format")
	}
	p.clearFailure(movieID, candidateID)
	// A cache write failure (full disk, permissions) must not hide an image
	// that was already downloaded and validated: the caller can still serve it.
	if _, putErr := p.Cache.Put(movieID, candidateID, normalized, width, height, response.Body); putErr != nil {
		return FetchResult{
			Data: response.Body, ContentType: normalized,
			Width: width, Height: height,
		}, nil
	}
	return FetchResult{
		Data: response.Body, ContentType: normalized,
		Width: width, Height: height,
	}, nil
}

// Status reports what the proxy knows without contacting upstream. ready means
// a validated copy is cached; failed means the most recent attempt failed
// recently; everything else is unknown until it is requested.
func (p *Proxy) Status(movieID, candidateID string) (string, CacheMeta) {
	p.init()
	// Metadata only: Status is called for every visible card, so it must not
	// read the image bytes back from disk.
	if meta, ok := p.Cache.Info(movieID, candidateID); ok {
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
	defer p.failMu.Unlock()
	p.failures[coverKey(movieID, candidateID)] = failureEntry{at: time.Now(), err: message}
	if len(p.failures) <= maxFailureEntries {
		return
	}
	cutoff := time.Now().Add(-5 * time.Minute)
	for key, item := range p.failures {
		if item.at.Before(cutoff) {
			delete(p.failures, key)
		}
	}
	if len(p.failures) <= maxFailureEntries {
		return
	}
	// Still over the hard cap: evict the oldest entries down to three quarters
	// so the next burst does not immediately trigger this sort again.
	type entry struct {
		key string
		at  time.Time
	}
	entries := make([]entry, 0, len(p.failures))
	for key, item := range p.failures {
		entries = append(entries, entry{key: key, at: item.at})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].at.Before(entries[j].at) })
	target := maxFailureEntries * 3 / 4
	for _, item := range entries {
		if len(p.failures) <= target {
			break
		}
		delete(p.failures, item.key)
	}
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
	case "webp":
		return "image/webp"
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
