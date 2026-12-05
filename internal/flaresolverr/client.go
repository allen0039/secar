// Package flaresolverr talks to a self-hosted FlareSolverr service so sources
// that sit behind a Cloudflare challenge can be solved out of band.
//
// The service exposes a single JSON endpoint (by convention "/v1") that accepts
// commands such as "request.get" and returns the solved HTML, final URL, cookies
// and user agent in a "solution" object. This package intentionally contains no
// bypass logic of its own: it only proxies a request to the operator's own
// FlareSolverr deployment.
package flaresolverr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultMaxTimeout is the ceiling FlareSolverr uses for one solve operation.
const DefaultMaxTimeout = 60 * time.Second

// ErrNotConfigured is returned when no service endpoint is set.
var ErrNotConfigured = errors.New("FlareSolverr endpoint is not configured")

// Client is a minimal FlareSolverr API client. It is safe for concurrent use.
type Client struct {
	endpoint   string
	httpClient *http.Client
}

// Close releases idle connections held by the client.
func (c *Client) Close() {
	if c == nil || c.httpClient == nil {
		return
	}
	if transport, ok := c.httpClient.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}

// Solution is the part of a FlareSolverr response callers care about.
type Solution struct {
	URL       string
	Status    int
	Headers   http.Header
	Body      []byte
	UserAgent string
}

// New returns a client for the given endpoint. The endpoint may be supplied
// with or without the trailing "/v1"; it is normalised either way.
func New(endpoint string, timeout time.Duration) (*Client, error) {
	normalized, err := NormalizeEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = DefaultMaxTimeout + 15*time.Second
	}
	// FlareSolverr normally runs on the LAN, so it must not inherit the global
	// HTTP(S)_PROXY used for scraping. A direct transport also keeps a broken
	// proxy from masking a healthy solver.
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &Client{
		endpoint:   normalized,
		httpClient: &http.Client{Timeout: timeout, Transport: transport},
	}, nil
}

// NormalizeEndpoint validates an operator-supplied endpoint and returns the full
// "/v1" command URL. A bare "http://host:port" gains the "/v1" suffix so the UI
// hint ("http://你的IP:端口/v1") and a plain address both work.
func NormalizeEndpoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrNotConfigured
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", errors.New("FlareSolverr endpoint must be an http:// or https:// URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("FlareSolverr endpoint must be an http:// or https:// URL")
	}
	path := strings.TrimRight(parsed.Path, "/")
	if !strings.HasSuffix(path, "/v1") {
		path += "/v1"
	}
	parsed.Path = path
	return parsed.String(), nil
}

// SolveRequest describes one page for FlareSolverr to fetch and solve.
type SolveRequest struct {
	Method  string
	URL     string
	Headers map[string]string
	Body    []byte
	// MaxTimeout bounds how long FlareSolverr waits for the challenge to clear.
	MaxTimeout time.Duration
}

type commandRequest struct {
	Cmd        string            `json:"cmd"`
	URL        string            `json:"url,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	PostData   string            `json:"postData,omitempty"`
	MaxTimeout int64             `json:"maxTimeout,omitempty"`
	Session    string            `json:"session,omitempty"`
}

type apiResponse struct {
	Status   string   `json:"status"`
	Message  string   `json:"message"`
	Session  string   `json:"session"`
	Solution solution `json:"solution"`
}

type solution struct {
	URL       string            `json:"url"`
	Status    int               `json:"status"`
	Headers   map[string]string `json:"headers"`
	Response  string            `json:"response"`
	UserAgent string            `json:"userAgent"`
}

// Solve asks FlareSolverr to fetch the URL and waits for the challenge to clear.
func (c *Client) Solve(ctx context.Context, req SolveRequest) (*Solution, error) {
	if c == nil || c.endpoint == "" {
		return nil, ErrNotConfigured
	}
	target := strings.TrimSpace(req.URL)
	if target == "" {
		return nil, errors.New("FlareSolverr request URL is required")
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	command := commandRequest{
		Cmd:     "request.get",
		URL:     target,
		Headers: req.Headers,
	}
	switch method {
	case "", http.MethodGet, http.MethodHead:
		command.Cmd = "request.get"
	case http.MethodPost:
		command.Cmd = "request.post"
		command.PostData = string(req.Body)
	default:
		return nil, fmt.Errorf("FlareSolverr does not support method %s", method)
	}
	maxTimeout := req.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = DefaultMaxTimeout
	}
	command.MaxTimeout = maxTimeout.Milliseconds()

	response, err := c.do(ctx, command)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(response.Status, "ok") {
		message := strings.TrimSpace(response.Message)
		if message == "" {
			message = "FlareSolverr returned an error"
		}
		return nil, errors.New(message)
	}
	headers := make(http.Header, len(response.Solution.Headers))
	for name, value := range response.Solution.Headers {
		headers.Set(name, value)
	}
	return &Solution{
		URL:       firstNonEmpty(response.Solution.URL, target),
		Status:    response.Solution.Status,
		Headers:   headers,
		Body:      []byte(response.Solution.Response),
		UserAgent: response.Solution.UserAgent,
	}, nil
}

// Ping verifies the service is reachable. When target is non-empty it performs a
// real solve against that page, which proves the browser/challenge pipeline
// works; an empty target checks that the API answers and a browser session can
// be created, which is the right health check when the upstream site itself may
// be down for unrelated reasons.
func (c *Client) Ping(ctx context.Context, target string) (time.Duration, error) {
	if c == nil || c.endpoint == "" {
		return 0, ErrNotConfigured
	}
	start := time.Now()
	if strings.TrimSpace(target) != "" {
		solution, err := c.Solve(ctx, SolveRequest{
			Method:     http.MethodGet,
			URL:        target,
			MaxTimeout: 25 * time.Second,
		})
		if err != nil {
			return 0, err
		}
		if solution.Status >= 400 {
			return 0, fmt.Errorf("FlareSolverr 探测页面返回 HTTP %d", solution.Status)
		}
		return time.Since(start), nil
	}
	response, err := c.do(ctx, commandRequest{Cmd: "sessions.create"})
	if err != nil {
		return 0, err
	}
	if response.Session != "" {
		_ = c.destroySession(ctx, response.Session)
	}
	if !strings.EqualFold(response.Status, "ok") {
		message := strings.TrimSpace(response.Message)
		if message == "" {
			message = "FlareSolverr returned an error"
		}
		return 0, errors.New(message)
	}
	return time.Since(start), nil
}

func (c *Client) destroySession(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	_, _ = c.do(ctx, commandRequest{Cmd: "sessions.destroy", Session: id})
	return nil
}

func (c *Client) do(ctx context.Context, command commandRequest) (*apiResponse, error) {
	payload, err := json.Marshal(command)
	if err != nil {
		return nil, errors.New("encode FlareSolverr command")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("build FlareSolverr request")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("connect FlareSolverr: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return nil, errors.New("read FlareSolverr response")
	}
	var decoded apiResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("FlareSolverr returned invalid JSON (HTTP %d)", response.StatusCode)
	}
	if response.StatusCode >= 400 && decoded.Message == "" {
		return nil, fmt.Errorf("FlareSolverr responded with HTTP %d", response.StatusCode)
	}
	return &decoded, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
