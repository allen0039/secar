package cover

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

type dohReply struct {
	Type int    `json:"type"`
	TTL  uint32 `json:"TTL"`
	Data string `json:"data"`
}

func fakeDoHServer(t *testing.T, answers map[string]map[string][]dohReply) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/dns-query" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Accept") != "application/dns-json" {
			http.Error(w, "unexpected accept", http.StatusBadRequest)
			return
		}
		name := r.URL.Query().Get("name")
		queryType := r.URL.Query().Get("type")
		replies, ok := answers[name][queryType]
		if !ok {
			replies = nil
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Status": 0,
			"Answer": replies,
		})
	}))
	return server, &calls
}

func fakeDoHProvider(t *testing.T, server *httptest.Server) dohProvider {
	t.Helper()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return dohProvider{
		name:      "test",
		endpoint:  "https://example.com:" + parsed.Port() + "/dns-query",
		bootstrap: []string{"127.0.0.1:" + parsed.Port()},
	}
}

func fakeDoHRoots(server *httptest.Server) *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return roots
}

func TestDoHResolverUsesFixedEndpointAndCaches(t *testing.T) {
	server, calls := fakeDoHServer(t, map[string]map[string][]dohReply{
		"real.example": {
			"A":    {{Type: 1, TTL: 120, Data: "93.184.216.34"}},
			"AAAA": {{Type: 28, TTL: 60, Data: "2606:2800:220:1:248:1893:25c8:1946"}},
		},
	})
	defer server.Close()
	resolver := newDoHResolver(fakeDoHProvider(t, server), fakeDoHRoots(server))
	addresses, err := resolver.Lookup(context.Background(), "ip", "real.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(addresses) != 2 {
		t.Fatalf("addresses = %v", addresses)
	}
	if calls.Load() != 2 {
		t.Fatalf("queries = %d, want one A and one AAAA query", calls.Load())
	}
	if _, err := resolver.Lookup(context.Background(), "ip", "REAL.EXAMPLE."); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("cached lookup hit the network: %d queries", calls.Load())
	}
}

func TestDoHResolverAnswersAreStillValidatedAsPublic(t *testing.T) {
	server, _ := fakeDoHServer(t, map[string]map[string][]dohReply{
		"fake.example": {
			"A": {{Type: 1, TTL: 120, Data: "198.18.0.34"}},
		},
		"mixed.example": {
			"A":    {{Type: 1, TTL: 120, Data: "93.184.216.34"}},
			"AAAA": {{Type: 28, TTL: 120, Data: "fc00::1"}},
		},
	})
	defer server.Close()
	resolver := newDoHResolver(fakeDoHProvider(t, server), fakeDoHRoots(server))

	fakeTarget, _ := url.Parse("https://fake.example/cover.jpg")
	err := GuardTargetWithLookup(context.Background(), fakeTarget, false, resolver.Lookup)
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("fake-IP target error = %v", err)
	}
	if _, err := GuardDialWithLookup(false, resolver.Lookup)(context.Background(), "tcp", "fake.example:443"); err == nil {
		t.Fatal("dial guard accepted the fake-IP answer")
	}

	mixedTarget, _ := url.Parse("https://mixed.example/cover.jpg")
	err = GuardTargetWithLookup(context.Background(), mixedTarget, false, resolver.Lookup)
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("mixed-answer target error = %v", err)
	}
}

func TestGuardDialWithLookupReturnsTheBoundAddress(t *testing.T) {
	server, _ := fakeDoHServer(t, map[string]map[string][]dohReply{
		"img.example": {
			"A":    {{Type: 1, TTL: 120, Data: "93.184.216.34"}},
			"AAAA": {{Type: 28, TTL: 120, Data: "2606:2800:220:1:248:1893:25c8:1946"}},
		},
	})
	defer server.Close()
	resolver := newDoHResolver(fakeDoHProvider(t, server), fakeDoHRoots(server))
	got, err := GuardDialWithLookup(false, resolver.Lookup)(context.Background(), "tcp", "img.example:8443")
	if err != nil {
		t.Fatal(err)
	}
	if got != "93.184.216.34:8443" {
		t.Fatalf("guard returned %q, want the validated IPv4 address", got)
	}
}

func TestDoHResolverFailureIsGeneric(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream down", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	resolver := newDoHResolver(fakeDoHProvider(t, server), fakeDoHRoots(server))
	_, err := resolver.Lookup(context.Background(), "ip", "secret.example")
	if err == nil {
		t.Fatal("a failing resolver returned an address")
	}
	for _, forbidden := range []string{"example.com", "dns-query", "secret.example", "http"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("resolver error leaked %q in %q", forbidden, err.Error())
		}
	}
}

func TestProxyDNSProvidersAreFixed(t *testing.T) {
	for name, provider := range map[string]dohProvider{
		ProxyDNSCloudflare: cloudflareDoHProvider,
		ProxyDNSGoogle:     googleDoHProvider,
	} {
		if !strings.HasPrefix(provider.endpoint, "https://") {
			t.Fatalf("%s endpoint is not HTTPS: %q", name, provider.endpoint)
		}
		if len(provider.bootstrap) == 0 {
			t.Fatalf("%s has no bootstrap address", name)
		}
		for _, address := range provider.bootstrap {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				t.Fatalf("%s bootstrap %q: %v", name, address, err)
			}
			if _, err := netip.ParseAddr(host); err != nil {
				t.Fatalf("%s bootstrap is not an IP literal: %q", name, address)
			}
		}
	}
	if lookup, err := ProxyDNSResolver(""); err != nil || lookup != nil {
		t.Fatalf("default resolver = %v, %v", lookup, err)
	}
	if _, err := ProxyDNSResolver("https://user:secret@evil.example/dns"); err == nil {
		t.Fatal("an arbitrary resolver URL was accepted as configuration")
	}
}

func TestDoHResolverRejectsNonZeroStatus(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"Status":2}`)
	}))
	defer server.Close()
	resolver := newDoHResolver(fakeDoHProvider(t, server), fakeDoHRoots(server))
	if _, err := resolver.Lookup(context.Background(), "ip", "real.example"); err == nil {
		t.Fatal("a non-zero DNS status was accepted")
	}
}
