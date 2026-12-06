package cover

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

// IPLookup is the resolver shape the cover guards use. The normal system
// resolver is used when no lookup is supplied.
type IPLookup func(context.Context, string, string) ([]netip.Addr, error)

// Supported cover-only proxy DNS providers. The value is selected explicitly in
// deployment configuration; an empty value keeps the system resolver and is the
// default.
const (
	ProxyDNSCloudflare = "cloudflare"
	ProxyDNSGoogle     = "google"
)

const (
	dohQueryTimeout      = 5 * time.Second
	dohMaxResponseBytes  = 64 << 10
	dohCacheMaxEntries   = 512
	dohCacheMinTTL       = 60 * time.Second
	dohCacheMaxTTL       = 5 * time.Minute
	dohDefaultCacheTTL   = 2 * time.Minute
	dohTypeA             = "A"
	dohTypeAAAA          = "AAAA"
	dohMaxAddressesCount = 32
)

// dohProvider is fixed in code rather than configured as a URL, so deployment
// configuration cannot turn the cover resolver into an open request entry or an
// SSRF pivot. bootstrap contains the only addresses dialed for a query.
type dohProvider struct {
	name      string
	endpoint  string
	bootstrap []string
}

var (
	cloudflareDoHProvider = dohProvider{
		name:     ProxyDNSCloudflare,
		endpoint: "https://cloudflare-dns.com/dns-query",
		bootstrap: []string{
			"1.1.1.1:443", "1.0.0.1:443",
			"[2606:4700:4700::1111]:443", "[2606:4700:4700::1001]:443",
		},
	}
	googleDoHProvider = dohProvider{
		name:     ProxyDNSGoogle,
		endpoint: "https://dns.google/resolve",
		bootstrap: []string{
			"8.8.8.8:443", "8.8.4.4:443",
			"[2001:4860:4860::8888]:443", "[2001:4860:4860::8844]:443",
		},
	}
)

// ProxyDNSResolver builds the optional cover-only resolver. The zero value
// (empty provider) returns a nil lookup and leaves every existing direct and
// system-resolver behaviour untouched.
//
// Privacy and availability: only a cover image hostname is sent, as a DNS
// QNAME, to the fixed provider. No cover URL path, query string, referer or
// cookie is included. Enabling the option discloses those hostnames to that
// provider for as long as the option is configured. If the provider is
// unreachable the cover fetch fails closed with a generic error; other sources
// and the global system resolver are unaffected.
func ProxyDNSResolver(provider string) (IPLookup, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "":
		return nil, nil
	case ProxyDNSCloudflare:
		return newDoHResolver(cloudflareDoHProvider, nil).Lookup, nil
	case ProxyDNSGoogle:
		return newDoHResolver(googleDoHProvider, nil).Lookup, nil
	default:
		return nil, errors.New("unsupported cover proxy DNS provider")
	}
}

type dohCacheEntry struct {
	addresses []netip.Addr
	expires   time.Time
}

type dohResolver struct {
	provider dohProvider
	client   *http.Client

	mu    sync.Mutex
	cache map[string]dohCacheEntry
}

func newDoHResolver(provider dohProvider, roots *x509.CertPool) *dohResolver {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	bootstrap := append([]string(nil), provider.bootstrap...)
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var lastErr error
			for _, address := range bootstrap {
				conn, err := dialer.DialContext(ctx, network, address)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				return nil, errors.New("cover resolver has no bootstrap address")
			}
			return nil, errors.New("cover resolver bootstrap unavailable")
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    roots,
		},
	}
	return &dohResolver{
		provider: provider,
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				// A DNS answer endpoint must not be able to move the query to an
				// unconfigured host.
				return http.ErrUseLastResponse
			},
		},
		cache: make(map[string]dohCacheEntry),
	}
}

// Lookup satisfies IPLookup. Every returned address is still checked by the
// cover public-address guard; a provider answering with private, fake-IP or
// otherwise non-public space is rejected there rather than trusted because it
// arrived over HTTPS.
func (d *dohResolver) Lookup(ctx context.Context, network, host string) ([]netip.Addr, error) {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return nil, errors.New("cover resolver host is missing")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	if cached, ok := d.cached(host); ok {
		return cached, nil
	}
	var (
		addresses []netip.Addr
		seen      = make(map[netip.Addr]struct{})
		ttl       = dohDefaultCacheTTL
	)
	for _, queryType := range []string{dohTypeA, dohTypeAAAA} {
		answers, answerTTL, err := d.query(ctx, host, queryType)
		if err != nil {
			return nil, err
		}
		if answerTTL > 0 && answerTTL < ttl {
			ttl = answerTTL
		}
		for _, addr := range answers {
			addr = addr.Unmap()
			if _, ok := seen[addr]; ok {
				continue
			}
			seen[addr] = struct{}{}
			addresses = append(addresses, addr)
			if len(addresses) >= dohMaxAddressesCount {
				break
			}
		}
		if len(addresses) >= dohMaxAddressesCount {
			break
		}
	}
	if len(addresses) == 0 {
		return nil, errors.New("cover resolver returned no address")
	}
	d.store(host, addresses, ttl)
	return cloneAddresses(addresses), nil
}

func (d *dohResolver) cached(host string) ([]netip.Addr, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.cache[host]
	if !ok {
		return nil, false
	}
	if !time.Now().Before(entry.expires) {
		delete(d.cache, host)
		return nil, false
	}
	return cloneAddresses(entry.addresses), true
}

func (d *dohResolver) store(host string, addresses []netip.Addr, ttl time.Duration) {
	if ttl < dohCacheMinTTL {
		ttl = dohCacheMinTTL
	}
	if ttl > dohCacheMaxTTL {
		ttl = dohCacheMaxTTL
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.cache) >= dohCacheMaxEntries {
		for key, entry := range d.cache {
			if !now.Before(entry.expires) {
				delete(d.cache, key)
			}
		}
		if len(d.cache) >= dohCacheMaxEntries {
			for key := range d.cache {
				delete(d.cache, key)
				break
			}
		}
	}
	d.cache[host] = dohCacheEntry{
		addresses: cloneAddresses(addresses),
		expires:   now.Add(ttl),
	}
}

func cloneAddresses(addresses []netip.Addr) []netip.Addr {
	return append([]netip.Addr(nil), addresses...)
}

type dohAnswer struct {
	Type int    `json:"type"`
	TTL  uint32 `json:"TTL"`
	Data string `json:"data"`
}

type dohResponse struct {
	Status int         `json:"Status"`
	Answer []dohAnswer `json:"Answer"`
}

func (d *dohResolver) query(ctx context.Context, host, queryType string) ([]netip.Addr, time.Duration, error) {
	queryCtx, cancel := context.WithTimeout(ctx, dohQueryTimeout)
	defer cancel()
	separator := "?"
	if strings.Contains(d.provider.endpoint, "?") {
		separator = "&"
	}
	queryURL := d.provider.endpoint + separator + "name=" + url.QueryEscape(host) + "&type=" + queryType
	request, err := http.NewRequestWithContext(queryCtx, http.MethodGet, queryURL, nil)
	if err != nil {
		return nil, 0, errors.New("cover resolver request failed")
	}
	request.Header.Set("Accept", "application/dns-json")
	response, err := d.client.Do(request)
	if err != nil {
		// Deliberately do not wrap the transport error: it contains the query URL,
		// which would put an image hostname into diagnostics.
		return nil, 0, errors.New("cover resolver query failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("cover resolver returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, dohMaxResponseBytes+1))
	if err != nil {
		return nil, 0, errors.New("cover resolver response read failed")
	}
	if len(body) > dohMaxResponseBytes {
		return nil, 0, errors.New("cover resolver response is too large")
	}
	var parsed dohResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, 0, errors.New("cover resolver response is malformed")
	}
	if parsed.Status != 0 {
		return nil, 0, errors.New("cover resolver reported a lookup failure")
	}
	wantType := 1
	if queryType == dohTypeAAAA {
		wantType = 28
	}
	var (
		addresses []netip.Addr
		ttl       time.Duration
	)
	for _, answer := range parsed.Answer {
		if answer.Type != wantType {
			// CNAME and other records are not addresses; never interpret their
			// data as one.
			continue
		}
		addr, err := netip.ParseAddr(strings.TrimSpace(answer.Data))
		if err != nil {
			continue
		}
		addresses = append(addresses, addr.Unmap())
		answerTTL := time.Duration(answer.TTL) * time.Second
		if answerTTL > 0 && (ttl == 0 || answerTTL < ttl) {
			ttl = answerTTL
		}
		if len(addresses) >= dohMaxAddressesCount {
			break
		}
	}
	return addresses, ttl, nil
}

// Close releases the resolver's idle HTTP connections. It is safe to call on a
// nil receiver.
func (d *dohResolver) Close() {
	if d == nil || d.client == nil {
		return
	}
	if transport, ok := d.client.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}
