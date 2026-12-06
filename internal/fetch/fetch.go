package fetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/proxy"
)

type Kind string

const (
	OK            Kind = "ok"
	NotFound      Kind = "not_found"
	Unauthorized  Kind = "unauthorized"
	Forbidden     Kind = "forbidden"
	RateLimited   Kind = "rate_limited"
	Challenge     Kind = "challenge"
	Blocked       Kind = "blocked"
	LoginRequired Kind = "login_required"
	ParseError    Kind = "parse_error"
	NetworkError  Kind = "network_error"
)

type Request struct {
	SourceID string
	Method   string
	URL      string
	Headers  map[string]string
	Body     []byte
	Purpose  string
	// NoCache keeps a response out of the conditional-GET cache. Credentials
	// and polling endpoints must set it so tokens never become cache keys and
	// unbounded offsets do not accumulate.
	NoCache bool
	// NoSolver keeps a credential-bearing request away from the out-of-band
	// challenge solver. Bot API tokens live in the URL path and must never be
	// forwarded to FlareSolverr.
	NoSolver bool
	// NoRedirect refuses to follow redirects. A server-chosen Location must not
	// replay a URL-path credential to another host or expose it through Referer.
	NoRedirect bool
	// ProtectRedirect opts a request into cross-origin credential stripping and
	// refusal of HTTPS→HTTP downgrades. It is deliberately opt-in so this
	// release does not change redirect behaviour for ordinary sources that were
	// already following redirects before the Telegram hardening landed.
	ProtectRedirect bool
	// URLGuard validates the initial target and every redirect hop before a
	// request is sent. Returning an error aborts the request, which lets image
	// proxying refuse private, loopback and link-local targets even when an
	// upstream redirects to one.
	URLGuard func(context.Context, *url.URL) error
	// DialGuard validates the address the transport is about to connect to and
	// returns the concrete address dialing must use. URLGuard runs before the
	// request, but DNS can answer differently (or a redirect can point at a name
	// that changes between the check and the dial). Resolving here and dialing
	// the returned address makes the validated peer the actual peer; the URL
	// host and TLS server name stay untouched. An empty return keeps the
	// original address. When set, the request uses a clone of the source
	// transport whose dialer calls this function with the real host:port.
	DialGuard func(context.Context, string, string) (string, error)
	// StripCredentialsOnProxy drops Cookie and Authorization when the route
	// goes through a configured proxy. An HTTP proxy resolves the origin
	// itself, so a connect-time address check cannot guarantee the peer; this
	// explicit policy keeps session credentials off that path.
	StripCredentialsOnProxy bool
	// AllowUnverifiedProxyRoute permits a request that sets DialGuard to use a
	// configured proxy even though the proxy resolves the target itself and the
	// connect-time check can only see the proxy. It is an explicit security
	// policy for deployments that trust their proxy; the default refuses such a
	// route rather than implying the target address was verified.
	AllowUnverifiedProxyRoute bool
	// VerifiedProxyTunnel routes an HTTP(S) proxy request through a CONNECT
	// tunnel whose destination is the concrete address DialGuard validated. The
	// proxy never resolves the target itself: DialGuard runs for the first
	// request and for every redirect hop, and the validated ip:port is what the
	// CONNECT request names. TLS still verifies the original hostname, so an
	// HTTP(S) proxy cannot substitute a certificate or redirect the tunnel to a
	// different peer. A plaintext HTTP target uses the same pinned tunnel, but
	// the proxy can observe and modify the payload, so proxied requests keep
	// StripCredentialsOnProxy in force. This flag replaces the weaker
	// AllowUnverifiedProxyRoute policy; it never permits an unvalidated route.
	VerifiedProxyTunnel bool
	// MaxBodyBytes, when positive, overrides the source body limit for
	// this request only. It lets a large one-off download (for example a
	// Telegram CSV) use a bigger bound without widening every Telegram call.
	MaxBodyBytes int64
}

// MaxRequestBodyBytes bounds a per-request body limit override. Bodies are read
// into memory, so an unbounded override would expose the process to OOM. The
// value is defined in config so the Telegram import ceiling cannot drift from
// what the fetcher actually accepts.
const MaxRequestBodyBytes = config.MaxRequestBodyBytes

type Response struct {
	Status    int
	Header    http.Header
	Body      []byte
	FinalURL  string
	FromCache bool
	Kind      Kind
}

type Error struct {
	Kind       Kind
	Status     int
	Message    string
	Err        error
	RetryAfter time.Duration
	ProxyMode  string
}

func (e *Error) Error() string {
	message := proxy.RedactText(e.Message)
	if e.Status > 0 {
		return fmt.Sprintf("%s (status %d)", message, e.Status)
	}
	return message
}

func (e *Error) Unwrap() error { return e.Err }

type TransportProvider interface {
	TransportFor(sourceID string) (*http.Transport, string, error)
}

// Solver is an optional out-of-band Cloudflare challenge solver (FlareSolverr).
// When a normal request comes back as a challenge page, the fetcher asks the
// solver to fetch the same URL and uses its HTML if it succeeds.
type Solver interface {
	Solve(ctx context.Context, req SolverRequest) (*SolverResult, error)
}

// SolverRequest mirrors a fetch.Request for the solver.
type SolverRequest struct {
	URL     string
	Headers map[string]string
}

// SolverResult is what a successful solve returns. Status 0 means "unspecified"
// and is treated as 200.
type SolverResult struct {
	Status   int
	Body     []byte
	FinalURL string
	Header   http.Header
}

type SourceOptions struct {
	MinInterval  time.Duration
	Timeout      time.Duration
	MaxRetries   int
	Concurrency  int
	MaxBodyBytes int64
}

type cacheEntry struct {
	Body         []byte
	ETag         string
	LastModified string
	Header       http.Header
	FinalURL     string
	StoredAt     time.Time
	LastUsed     time.Time
}

type sourceState struct {
	options      SourceOptions
	limiter      chan struct{}
	mu           sync.Mutex
	lastCall     time.Time
	blockedUntil time.Time
}

type transportLease struct {
	transport *http.Transport
	mode      string
	timeout   time.Duration
}

type Fetcher struct {
	provider          TransportProvider
	challengeSolver   Solver
	states            map[string]*sourceState
	mu                sync.RWMutex
	cache             map[string]cacheEntry
	cacheBytes        int64
	cacheTimer        *time.Timer
	logger            *slog.Logger
	backoff           time.Duration
	challengeCooldown time.Duration
	cacheMaxEntries   int
	cacheMaxBytes     int64
	cacheTTL          time.Duration
}

// Cache bounds. The cache exists to make conditional GETs cheap, not to keep
// every response forever: an unbounded map grew with every unique URL,
// including Telegram's monotonically increasing getUpdates offsets.
const (
	defaultCacheMaxEntries = 128
	defaultCacheMaxBytes   = 8 << 20
	defaultCacheTTL        = 5 * time.Minute
)

func New(provider TransportProvider, cfg config.Config, logger *slog.Logger) *Fetcher {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	states := make(map[string]*sourceState)
	for name, source := range cfg.Sources {
		states[name] = newState(SourceOptions{
			MinInterval:  source.MinInterval.Duration(),
			Timeout:      source.Timeout.Duration(),
			MaxRetries:   source.MaxRetries,
			Concurrency:  source.Concurrency,
			MaxBodyBytes: source.MaxBodyBytes,
		})
	}
	for name, source := range cfg.Delivery {
		states[name] = newState(SourceOptions{
			MinInterval:  source.MinInterval.Duration(),
			Timeout:      source.Timeout.Duration(),
			MaxRetries:   source.MaxRetries,
			Concurrency:  source.Concurrency,
			MaxBodyBytes: source.MaxBodyBytes,
		})
	}
	return &Fetcher{
		provider:          provider,
		states:            states,
		cache:             make(map[string]cacheEntry),
		logger:            logger,
		backoff:           100 * time.Millisecond,
		challengeCooldown: 15 * time.Minute,
		cacheMaxEntries:   defaultCacheMaxEntries,
		cacheMaxBytes:     defaultCacheMaxBytes,
		cacheTTL:          defaultCacheTTL,
	}
}

// SetSolver installs an optional challenge solver. Passing nil disables the
// fallback; the fetcher keeps working exactly as before for every source.
func (f *Fetcher) SetSolver(solver Solver) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.challengeSolver = solver
}

// Solver returns the currently installed solver, if any.
func (f *Fetcher) Solver() Solver {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.challengeSolver
}

func newState(options SourceOptions) *sourceState {
	if options.Timeout <= 0 {
		options.Timeout = 30 * time.Second
	}
	if options.Concurrency <= 0 {
		options.Concurrency = 1
	}
	if options.MaxBodyBytes <= 0 {
		options.MaxBodyBytes = 8 << 20
	}
	if options.MaxRetries < 0 {
		options.MaxRetries = 0
	}
	return &sourceState{options: options, limiter: make(chan struct{}, options.Concurrency)}
}

func (f *Fetcher) Get(ctx context.Context, req Request) (*Response, error) {
	req.Method = http.MethodGet
	return f.Do(ctx, req)
}

func (f *Fetcher) Do(ctx context.Context, req Request) (*Response, error) {
	if strings.TrimSpace(req.SourceID) == "" {
		return nil, &Error{Kind: NetworkError, Message: "source is required"}
	}
	if strings.TrimSpace(req.URL) == "" {
		return nil, &Error{Kind: NetworkError, Message: "request URL is required"}
	}
	if req.MaxBodyBytes < 0 {
		return nil, &Error{Kind: NetworkError, Message: "request body limit must be positive"}
	}
	if req.MaxBodyBytes > MaxRequestBodyBytes {
		return nil, &Error{Kind: NetworkError, Message: "request body limit exceeds maximum"}
	}
	state := f.state(req.SourceID)
	if state == nil {
		return nil, &Error{Kind: NetworkError, Message: "source is not configured"}
	}
	paused := func() *Error {
		err := state.challengeBlockError(time.Now())
		if err == nil {
			return nil
		}
		f.logger.Warn("source paused after challenge page",
			"source", req.SourceID,
			"purpose", req.Purpose,
			"kind", err.Kind,
		)
		return err
	}
	if err := paused(); err != nil {
		return nil, err
	}
	select {
	case state.limiter <- struct{}{}:
		defer func() { <-state.limiter }()
	case <-ctx.Done():
		return nil, &Error{Kind: NetworkError, Message: "request canceled while waiting for source rate limit", Err: ctx.Err()}
	}
	// Another in-flight request may have hit a challenge while this request was
	// waiting for the source limiter. Re-check after acquiring the slot so the
	// cooldown cannot be bypassed by requests that already passed the first gate.
	if err := paused(); err != nil {
		return nil, err
	}
	lease, err := f.transportLease(req.SourceID, state)
	if err != nil {
		return nil, err
	}

	// Only plain GETs are cacheable. POST bodies and requests marked NoCache
	// (login, Telegram polling, Emby sync) never enter the cache, so
	// credentials in URLs cannot become persistent cache keys.
	cacheable := req.Method == http.MethodGet && !req.NoCache && len(req.Body) == 0
	cacheKey := ""
	var cached cacheEntry
	hasCache := false
	if cacheable {
		cookieHash := sha256.Sum256([]byte(req.Headers["Cookie"]))
		cacheKey = req.SourceID + "\x00" + req.Method + "\x00" + req.URL + "\x00" + hex.EncodeToString(cookieHash[:])
		cached, hasCache = f.getCache(cacheKey)
	}
	var lastErr *Error
	var lastResponse *Response
	for attempt := 0; attempt <= state.options.MaxRetries; attempt++ {
		if err := waitForInterval(ctx, state, f.logger, req.SourceID); err != nil {
			return nil, err
		}
		response, err := f.execute(ctx, req, state, lease, cached, hasCache)
		if err == nil {
			if response.Status == http.StatusNotModified && hasCache {
				response.Body = append([]byte(nil), cached.Body...)
				response.Header = cached.Header.Clone()
				response.FinalURL = cached.FinalURL
				// The caller receives a complete cached representation, so expose
				// the logical successful status. Keeping 304 here made callers
				// that require a 2xx response reject valid cached bodies.
				response.Status = http.StatusOK
				response.FromCache = true
				response.Kind = OK
			} else if response.Kind == OK && cacheable {
				f.storeCache(cacheKey, response)
			}
			return response, nil
		}
		lastResponse = response
		lastErr = err
		if err.Kind == Challenge {
			state.pauseForChallenge(f.challengeCooldown)
		}
		if !retryable(err) || attempt == state.options.MaxRetries {
			break
		}
		delay := f.backoff << attempt
		if delay > 2*time.Second {
			delay = 2 * time.Second
		}
		if err.Status == http.StatusTooManyRequests {
			delay = maxDuration(delay, err.RetryAfter)
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, &Error{Kind: NetworkError, Message: "request canceled during retry", Err: ctx.Err()}
		}
	}
	host := ""
	if parsed, err := url.Parse(req.URL); err == nil {
		host = parsed.Host
	}
	f.logger.Warn("fetch failed",
		"source", req.SourceID,
		"purpose", req.Purpose,
		"proxy_mode", lastErr.ProxyMode,
		"kind", lastErr.Kind,
		"status", lastErr.Status,
		"host", host,
	)
	return lastResponse, lastErr
}

func (f *Fetcher) transportLease(sourceID string, state *sourceState) (*transportLease, *Error) {
	transport, mode, err := f.provider.TransportFor(sourceID)
	if err != nil {
		return nil, &Error{Kind: NetworkError, Message: "transport unavailable", Err: err}
	}
	timeout := state.options.Timeout
	if provider, ok := f.provider.(interface{ RequestTimeout() time.Duration }); ok {
		if runtimeTimeout := provider.RequestTimeout(); runtimeTimeout > 0 && (timeout <= 0 || runtimeTimeout < timeout) {
			timeout = runtimeTimeout
		}
	}
	return &transportLease{transport: transport, mode: mode, timeout: timeout}, nil
}

func (f *Fetcher) execute(ctx context.Context, req Request, state *sourceState, lease *transportLease, cached cacheEntry, hasCache bool) (*Response, *Error) {
	transport, mode := lease.transport, lease.mode
	maxBytes := state.options.MaxBodyBytes
	if req.MaxBodyBytes > 0 {
		maxBytes = req.MaxBodyBytes
	}
	result := func(response *Response, fetchErr *Error) (*Response, *Error) {
		if fetchErr != nil && fetchErr.ProxyMode == "" {
			fetchErr.ProxyMode = mode
		}
		return response, fetchErr
	}
	requestCtx, cancel := context.WithTimeout(ctx, lease.timeout)
	defer cancel()
	if req.URLGuard != nil {
		parsed, parseErr := url.Parse(req.URL)
		if parseErr != nil || req.URLGuard(requestCtx, parsed) != nil {
			return result(nil, &Error{Kind: NetworkError, Message: "request target rejected"})
		}
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	httpReq, err := http.NewRequestWithContext(requestCtx, method, req.URL, bytes.NewReader(req.Body))
	if err != nil {
		return result(nil, &Error{Kind: NetworkError, Message: "request construction failed"})
	}
	for key, value := range req.Headers {
		httpReq.Header.Set(key, value)
	}
	if httpReq.Header.Get("User-Agent") == "" {
		httpReq.Header.Set("User-Agent", "mgbd/0.1 (+local M0)")
	}
	if hasCache {
		if cached.ETag != "" {
			httpReq.Header.Set("If-None-Match", cached.ETag)
		}
		if cached.LastModified != "" {
			httpReq.Header.Set("If-Modified-Since", cached.LastModified)
		}
	}
	var proxySelect func(*http.Request) (*url.URL, error)
	if transport != nil {
		proxySelect = transport.Proxy
	}
	proxied := false
	if proxySelect != nil {
		proxyURL, proxyErr := proxySelect(httpReq)
		if proxyErr != nil {
			return result(nil, &Error{Kind: NetworkError, Message: "proxy selection failed"})
		}
		proxied = proxyURL != nil
	}
	if req.DialGuard != nil && proxied && !req.AllowUnverifiedProxyRoute && !req.VerifiedProxyTunnel {
		// A proxy resolves the destination itself; the local dialer only sees the
		// proxy address, so the target policy cannot be enforced. Refusing is the
		// default: stripping credentials alone does not stop a proxy from reaching
		// a restricted address.
		return result(nil, &Error{Kind: NetworkError, Message: "proxied request target cannot be verified"})
	}
	if req.StripCredentialsOnProxy && (proxied || (req.VerifiedProxyTunnel && proxySelect != nil)) {
		// A proxied route lets the proxy observe the request (and, for plaintext
		// HTTP, modify it). The verified tunnel decides the proxy per hop, so strip
		// whenever the request could travel through one, not only when the first
		// hop happens to be proxied.
		httpReq.Header.Del("Cookie")
		httpReq.Header.Del("Authorization")
		httpReq.Header.Del("Proxy-Authorization")
	}
	if req.VerifiedProxyTunnel {
		// Proxy authentication belongs only on the CONNECT request the tunnel
		// dialer builds. It must never be copied into an origin request.
		httpReq.Header.Del("Proxy-Authorization")
	}
	switch {
	case req.DialGuard != nil && req.VerifiedProxyTunnel && proxySelect != nil:
		// The proxy will receive a CONNECT for the concrete address the guard
		// approved, not for the hostname. The transport therefore keeps doing TLS
		// with the original URL host as the server name, while the proxy has no
		// opportunity to re-resolve the target to another peer.
		transport = newVerifiedProxyTransport(transport, proxySelect, req.DialGuard, requestCtx)
		defer transport.CloseIdleConnections()
	case req.DialGuard != nil && transport != nil && !proxied:
		// A connect-time guard needs a transport whose dialer it owns. Clone the
		// shared source transport for this request and release its idle pool when
		// the request finishes; the configured transport itself is never mutated,
		// so concurrent requests keep their existing behaviour.
		guarded := transport.Clone()
		baseDial := guarded.DialContext
		if baseDial == nil {
			dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
			baseDial = dialer.DialContext
		}
		guarded.DialContext = func(dialCtx context.Context, network, address string) (net.Conn, error) {
			dialAddress, err := req.DialGuard(dialCtx, network, address)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(dialAddress) != "" {
				// Dial the address the guard actually validated. Handing the
				// original hostname back to the resolver would let a second DNS
				// answer (or a poisoned cache) select a different peer after the
				// check, which is the rebinding gap this guard exists to close.
				address = dialAddress
			}
			return baseDial(dialCtx, network, address)
		}
		transport = guarded
		defer transport.CloseIdleConnections()
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if req.NoRedirect {
				// Do not replay a URL credential to a Location chosen by the
				// upstream server. The caller sees the 3xx as an error instead.
				return http.ErrUseLastResponse
			}
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URLGuard != nil {
				if guardErr := req.URLGuard(requestCtx, next.URL); guardErr != nil {
					return guardErr
				}
			}
			if !req.ProtectRedirect && !telegramRequest(req) {
				// Legacy redirect handling for ordinary sources: this release
				// scopes the cross-origin stripping and downgrade refusal to
				// requests that explicitly opted in, plus Telegram as defence in
				// depth in case a Bot API call forgets NoRedirect.
				return nil
			}
			previous := next.URL
			if len(via) > 0 {
				previous = via[len(via)-1].URL
			}
			if strings.EqualFold(previous.Scheme, "https") && !strings.EqualFold(next.URL.Scheme, "https") {
				// Never downgrade an authenticated request to plaintext.
				return http.ErrUseLastResponse
			}
			if !strings.EqualFold(previous.Host, next.URL.Host) {
				// Go already drops Authorization/Cookie on a domain change, but
				// custom credential headers and a Referer containing the original
				// query string would still cross origins. Strip them together.
				stripCrossOriginRedirectHeaders(next.Header)
			}
			return nil
		},
	}
	httpResp, err := client.Do(httpReq)
	if err != nil {
		// A transport-level failure can still be a TLS/JS challenge injected at
		// the connection layer. Give the solver one chance before classifying it
		// as a plain network error.
		if method == http.MethodGet && solverAllowed(req) {
			if solved, ok := f.solveChallenge(ctx, req, maxBytes); ok {
				return result(solved, nil)
			}
		}
		message := "network error via " + mode + " transport"
		if mode == "direct" {
			message = "network error via direct transport"
		}
		return result(nil, &Error{Kind: NetworkError, Message: message, Err: fmt.Errorf("redacted transport failure")})
	}
	defer httpResp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxBytes+1))
	if err != nil {
		return result(nil, &Error{Kind: NetworkError, Status: httpResp.StatusCode, Message: "response body read failed", Err: err})
	}
	if int64(len(body)) > maxBytes {
		return result(nil, &Error{Kind: NetworkError, Status: httpResp.StatusCode, Message: "response body exceeds configured limit"})
	}
	response := &Response{
		Status:   httpResp.StatusCode,
		Header:   httpResp.Header.Clone(),
		Body:     body,
		FinalURL: httpResp.Request.URL.String(),
	}
	if httpResp.StatusCode == http.StatusNotModified {
		if !hasCache {
			response.Kind = NetworkError
			return result(response, &Error{
				Kind: NetworkError, Status: httpResp.StatusCode,
				Message: "unexpected not-modified response without cache",
			})
		}
		response.Kind = OK
		return response, nil
	}
	challenge := DetectChallenge(httpResp.Request.URL, httpResp.Header, body)
	// A Cloudflare/anti-bot challenge is not a hard failure when an operator has
	// deployed FlareSolverr: retry that single GET through the solver and, if it
	// returns real HTML, hand the caller a normal 200 response.
	if challenge != "" && method == http.MethodGet && solverAllowed(req) && solverableChallenge(challenge) {
		if solved, ok := f.solveChallenge(ctx, req, maxBytes); ok {
			return result(solved, nil)
		}
	}
	switch httpResp.StatusCode {
	case http.StatusOK:
		if challenge != "" {
			kind := challengeKind(challenge)
			response.Kind = kind
			return result(response, &Error{Kind: kind, Status: httpResp.StatusCode, Message: challenge})
		}
		response.Kind = OK
		return response, nil
	case http.StatusNotFound:
		response.Kind = NotFound
		return result(response, &Error{Kind: NotFound, Status: httpResp.StatusCode, Message: "resource not found"})
	case http.StatusUnauthorized:
		response.Kind = Unauthorized
		return result(response, &Error{Kind: Unauthorized, Status: httpResp.StatusCode, Message: "authentication required"})
	case http.StatusForbidden:
		if challenge != "" {
			kind := challengeKind(challenge)
			response.Kind = kind
			return result(response, &Error{Kind: kind, Status: httpResp.StatusCode, Message: challenge})
		}
		response.Kind = Forbidden
		return result(response, &Error{Kind: Forbidden, Status: httpResp.StatusCode, Message: "access forbidden"})
	case http.StatusTooManyRequests:
		response.Kind = RateLimited
		return result(response, &Error{
			Kind: RateLimited, Status: httpResp.StatusCode, Message: "rate limited",
			RetryAfter: retryAfterDelay(httpResp.Header),
		})
	default:
		if httpResp.StatusCode >= 500 {
			response.Kind = NetworkError
			return result(response, &Error{Kind: NetworkError, Status: httpResp.StatusCode, Message: "upstream server error"})
		}
		response.Kind = NetworkError
		return result(response, &Error{Kind: NetworkError, Status: httpResp.StatusCode, Message: "unexpected upstream status"})
	}
}

// telegramRequest recognizes today's Bot API calls even when a caller forgets
// NoSolver. Bot API tokens sit in the URL path, so they must never be handed to
// FlareSolverr or replayed through a redirect.
func telegramRequest(req Request) bool {
	if strings.EqualFold(req.SourceID, "telegram") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(req.Purpose), "telegram_")
}

// solverAllowed reports whether the challenge solver may receive this request.
func solverAllowed(req Request) bool {
	return !req.NoSolver && !telegramRequest(req)
}

// stripCrossOriginRedirectHeaders removes credentials and the synthesised
// Referer before a redirect is followed to another host. The standard library
// already drops Authorization and Cookie on a domain change, but caller-defined
// credential headers and a Referer carrying the original query do not have to
// cross origins with the request.
func stripCrossOriginRedirectHeaders(header http.Header) {
	for _, name := range []string{
		"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Referer",
		"X-Api-Key", "X-Auth-Token", "X-Csrf-Token", "X-Xsrf-Token",
	} {
		header.Del(name)
	}
}

// solverableChallenge limits the FlareSolverr fallback to challenges the service
// can actually clear. Login pages and site-level network blocks must not be
// routed through it: solving those would silently swap the operator's account
// state or hide a regional block.
func solverableChallenge(reason string) bool {
	switch reason {
	case "cloudflare challenge page", "cloudflare turnstile challenge page",
		"site anti-bot challenge page", "captcha verification page":
		return true
	default:
		return false
	}
}

// solveChallenge asks the configured solver to fetch the URL. It returns a
// ready-to-use response only when the solver produced a non-challenge body; any
// error or leftover challenge marker means the original fetch error stands.
func (f *Fetcher) solveChallenge(ctx context.Context, req Request, maxBytes int64) (*Response, bool) {
	solver := f.Solver()
	if solver == nil {
		return nil, false
	}
	headers := make(map[string]string, len(req.Headers))
	for key, value := range req.Headers {
		headers[key] = value
	}
	solved, err := solver.Solve(ctx, SolverRequest{URL: req.URL, Headers: headers})
	if err != nil || solved == nil {
		f.logger.Warn("challenge solver failed",
			"source", req.SourceID,
			"purpose", req.Purpose,
		)
		return nil, false
	}
	if len(solved.Body) == 0 || int64(len(solved.Body)) > maxBytes {
		return nil, false
	}
	finalURL, parseErr := url.Parse(firstNonEmpty(solved.FinalURL, req.URL))
	if parseErr != nil {
		finalURL = nil
	}
	finalURL = nonNilURL(finalURL, req.URL)
	challenge := DetectChallenge(finalURL, solved.Header, solved.Body)
	if challenge != "" {
		return nil, false
	}
	status := solved.Status
	if status == 0 {
		status = http.StatusOK
	}
	if status < 200 || status >= 300 {
		return nil, false
	}
	header := solved.Header
	if header == nil {
		header = make(http.Header)
	}
	response := &Response{
		Status:   status,
		Header:   header,
		Body:     solved.Body,
		FinalURL: finalURL.String(),
		Kind:     OK,
	}
	f.logger.Info("challenge solved via FlareSolverr",
		"source", req.SourceID,
		"purpose", req.Purpose,
	)
	return response, true
}

func nonNilURL(parsed *url.URL, raw string) *url.URL {
	if parsed != nil {
		return parsed
	}
	fallback, err := url.Parse(raw)
	if err != nil {
		return &url.URL{}
	}
	return fallback
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func challengeKind(reason string) Kind {
	if reason == "login page" {
		return LoginRequired
	}
	if reason == "network blocked by site" {
		return Blocked
	}
	return Challenge
}

func retryable(err *Error) bool {
	if err.Kind == NetworkError || err.Kind == RateLimited {
		return err.Status == 0 || err.Status >= 500 || err.Status == http.StatusTooManyRequests
	}
	return false
}

func retryAfterDelay(header http.Header) time.Duration {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		delay := time.Duration(seconds) * time.Second
		if delay > 5*time.Second {
			return 5 * time.Second
		}
		return delay
	}
	if when, err := http.ParseTime(value); err == nil {
		delay := time.Until(when)
		if delay > 0 && delay <= 5*time.Second {
			return delay
		}
	}
	return 0
}

func waitForInterval(ctx context.Context, state *sourceState, logger *slog.Logger, sourceID string) *Error {
	if state.options.MinInterval <= 0 {
		state.mu.Lock()
		state.lastCall = time.Now()
		state.mu.Unlock()
		return nil
	}
	state.mu.Lock()
	wait := time.Until(state.lastCall.Add(state.options.MinInterval))
	if wait < 0 {
		wait = 0
	}
	state.lastCall = time.Now().Add(wait)
	state.mu.Unlock()
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			logger.Debug("rate limit canceled", "source", sourceID)
			return &Error{Kind: NetworkError, Message: "request canceled while rate limited", Err: ctx.Err()}
		}
	}
	return nil
}

func (s *sourceState) pauseForChallenge(cooldown time.Duration) {
	if cooldown <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blockedUntil = time.Now().Add(cooldown)
}

func (s *sourceState) challengeBlockError(now time.Time) *Error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blockedUntil.IsZero() || !now.Before(s.blockedUntil) {
		return nil
	}
	return &Error{
		Kind:    Challenge,
		Message: "source paused after challenge page",
	}
}

func (f *Fetcher) state(sourceID string) *sourceState {
	f.mu.RLock()
	state := f.states[sourceID]
	f.mu.RUnlock()
	if state != nil {
		return state
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if state = f.states[sourceID]; state != nil {
		return state
	}
	state = newState(SourceOptions{Timeout: 30 * time.Second, MaxBodyBytes: 8 << 20})
	f.states[sourceID] = state
	return state
}

func (f *Fetcher) getCache(key string) (cacheEntry, bool) {
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.cache[key]
	if !ok {
		return cacheEntry{}, false
	}
	if f.cacheTTL > 0 && now.Sub(entry.StoredAt) >= f.cacheTTL {
		f.cacheBytes -= int64(len(entry.Body))
		delete(f.cache, key)
		return cacheEntry{}, false
	}
	entry.LastUsed = now
	f.cache[key] = entry
	return entry, true
}

func (f *Fetcher) storeCache(key string, response *Response) {
	if response.Status != http.StatusOK || len(response.Body) == 0 {
		return
	}
	etag := response.Header.Get("ETag")
	lastModified := response.Header.Get("Last-Modified")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cache == nil {
		return
	}
	if previous, ok := f.cache[key]; ok {
		f.cacheBytes -= int64(len(previous.Body))
		delete(f.cache, key)
	}
	if (etag == "" && lastModified == "") || int64(len(response.Body)) > f.cacheMaxBytes {
		return
	}
	now := time.Now()
	entry := cacheEntry{
		Body:         append([]byte(nil), response.Body...),
		ETag:         etag,
		LastModified: lastModified,
		Header:       response.Header.Clone(),
		FinalURL:     response.FinalURL,
		StoredAt:     now,
		LastUsed:     now,
	}
	f.cache[key] = entry
	f.cacheBytes += int64(len(entry.Body))
	f.pruneCacheLocked(now)
	if f.cacheTimer == nil && f.cacheTTL > 0 {
		f.cacheTimer = time.AfterFunc(f.cacheTTL, f.expireCache)
	}
}

func (f *Fetcher) expireCache() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cacheTimer == nil {
		return
	}
	f.pruneCacheLocked(time.Now())
	var next time.Time
	for _, entry := range f.cache {
		expires := entry.StoredAt.Add(f.cacheTTL)
		if next.IsZero() || expires.Before(next) {
			next = expires
		}
	}
	if next.IsZero() {
		f.cacheTimer = nil
		return
	}
	f.cacheTimer.Reset(time.Until(next))
}

func (f *Fetcher) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cacheTimer != nil {
		f.cacheTimer.Stop()
		f.cacheTimer = nil
	}
	f.cache = nil
	f.cacheBytes = 0
}

// pruneCacheLocked enforces the TTL, entry-count, and total-byte limits. It
// evicts least-recently-used entries first. Callers must hold f.mu.
func (f *Fetcher) pruneCacheLocked(now time.Time) {
	if f.cacheTTL > 0 {
		for key, entry := range f.cache {
			if now.Sub(entry.StoredAt) >= f.cacheTTL {
				f.cacheBytes -= int64(len(entry.Body))
				delete(f.cache, key)
			}
		}
	}
	for len(f.cache) > f.cacheMaxEntries || f.cacheBytes > f.cacheMaxBytes {
		oldestKey := ""
		var oldest time.Time
		for key, entry := range f.cache {
			if oldestKey == "" || entry.LastUsed.Before(oldest) {
				oldestKey, oldest = key, entry.LastUsed
			}
		}
		if oldestKey == "" {
			return
		}
		f.cacheBytes -= int64(len(f.cache[oldestKey].Body))
		delete(f.cache, oldestKey)
	}
}

// CacheStats exposes the current cache size for tests and diagnostics.
func (f *Fetcher) CacheStats() (entries int, bytes int64) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.cache), f.cacheBytes
}

// DetectChallenge returns a non-sensitive reason when the page is a login,
// captcha, or anti-bot interstitial rather than content. Normal pages that
// merely contain a sign-in link are not treated as challenges.
func DetectChallenge(finalURL *url.URL, header http.Header, body []byte) string {
	lowerHeader := strings.ToLower(header.Get("Content-Type"))
	if lowerHeader != "" && !strings.Contains(lowerHeader, "text/html") && !strings.Contains(lowerHeader, "text/plain") {
		return ""
	}
	prefix := body
	if len(prefix) > 512<<10 {
		prefix = prefix[:512<<10]
	}
	lower := strings.ToLower(string(prefix))
	cloudflareMarkers := []string{
		"just a moment...",
		"attention required! | cloudflare",
		"enable javascript and cookies to continue",
		"cf-chl-widget",
		"cf_chl_opt",
	}
	for _, marker := range cloudflareMarkers {
		if strings.Contains(lower, marker) {
			return "cloudflare challenge page"
		}
	}
	turnstileMarkers := []string{
		"challenges.cloudflare.com/turnstile",
		"cf-turnstile",
		"<title>security verification</title>",
	}
	for _, marker := range turnstileMarkers {
		if strings.Contains(lower, marker) {
			return "cloudflare turnstile challenge page"
		}
	}
	antiBotMarkers := []string{
		"var safeid=",
		"static/safe/js/",
	}
	for _, marker := range antiBotMarkers {
		if strings.Contains(lower, marker) {
			return "site anti-bot challenge page"
		}
	}
	captchaMarkers := []string{
		"verify you are human",
		"complete the captcha",
		"captcha challenge",
		"g-recaptcha",
		"h-captcha",
	}
	for _, marker := range captchaMarkers {
		if strings.Contains(lower, marker) {
			return "captcha verification page"
		}
	}
	blockedMarkers := []string{
		"due to copyright restrictions",
		"network you are using cannot access the content",
	}
	for _, marker := range blockedMarkers {
		if strings.Contains(lower, marker) {
			return "network blocked by site"
		}
	}
	if finalURL != nil {
		path := strings.ToLower(finalURL.Path)
		if strings.Contains(path, "sign_in") || strings.Contains(path, "login") {
			hasPass := strings.Contains(lower, `type="pass`) || strings.Contains(lower, `type='pass`)
			if hasPass {
				return "login page"
			}
		}
	}
	return ""
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
