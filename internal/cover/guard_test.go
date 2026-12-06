package cover

import (
	"context"
	"net/netip"
	"net/url"
	"testing"
)

func TestGuardTargetRejectsNonPublicAddresses(t *testing.T) {
	cases := []string{
		"http://127.0.0.1/x.jpg",
		"http://10.1.2.3/x.jpg",
		"http://172.16.4.5/x.jpg",
		"http://192.168.1.9/x.jpg",
		"http://169.254.1.1/x.jpg",
		"http://100.64.0.7/x.jpg",
		"http://0.0.0.0/x.jpg",
		"http://[::1]/x.jpg",
		"http://[fc00::1]/x.jpg",
		"http://[fe80::1]/x.jpg",
		"http://localhost/x.jpg",
		"http://printer.local/x.jpg",
		"http://user@1.1.1.1/x.jpg",
		"ftp://1.1.1.1/x.jpg",
	}
	for _, raw := range cases {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if err := GuardTarget(context.Background(), parsed, false); err == nil {
			t.Fatalf("%s was accepted", raw)
		}
	}
}

func TestGuardTargetAcceptsPublicAddresses(t *testing.T) {
	for _, raw := range []string{
		"https://1.1.1.1/x.jpg",
		"https://[2606:4700:4700::1111]/x.jpg",
	} {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := GuardTarget(context.Background(), parsed, false); err != nil {
			t.Fatalf("%s rejected: %v", raw, err)
		}
	}
}

func TestGuardTargetAllowPrivateIsExplicit(t *testing.T) {
	parsed, _ := url.Parse("http://127.0.0.1:9000/x.jpg")
	if err := GuardTarget(context.Background(), parsed, true); err != nil {
		t.Fatalf("explicit private allowance rejected: %v", err)
	}
}

func TestValidateCoverURL(t *testing.T) {
	for _, raw := range []string{"", "/covers/a.jpg", "javascript:alert(1)", "http://", "https://user@x.test/a.jpg"} {
		if err := ValidateCoverURL(raw); err == nil {
			t.Fatalf("%q was accepted", raw)
		}
	}
	if err := ValidateCoverURL("https://img.test/a.jpg"); err != nil {
		t.Fatal(err)
	}
}

func TestGuardDialRejectsPrivateAddresses(t *testing.T) {
	ctx := context.Background()
	guard := GuardDial(false)
	for _, address := range []string{"127.0.0.1:80", "[::1]:443", "10.0.0.5:8080", "169.254.1.1:80"} {
		if _, err := guard(ctx, "tcp", address); err == nil {
			t.Fatalf("dial guard accepted %s", address)
		}
	}
	if got, err := guard(ctx, "tcp", "8.8.8.8:443"); err != nil || got != "8.8.8.8:443" {
		t.Fatalf("dial guard public address = %q, %v", got, err)
	}
	if _, err := guard(ctx, "tcp", "not-an-address"); err == nil {
		t.Fatal("dial guard accepted a malformed address")
	}
	if got, err := GuardDial(true)(ctx, "tcp", "127.0.0.1:80"); err != nil || got != "127.0.0.1:80" {
		t.Fatalf("explicit private allowance was ignored: %q, %v", got, err)
	}
}

func TestGuardDialReturnsTheAddressItValidated(t *testing.T) {
	ctx := context.Background()
	public := netip.MustParseAddr("93.184.216.34")
	private := netip.MustParseAddr("10.0.0.8")
	lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip" || host != "img.example.test" {
			t.Fatalf("unexpected lookup %s %s", network, host)
		}
		return []netip.Addr{public, netip.MustParseAddr("2606:4700:4700::1111")}, nil
	}
	got, err := guardDial(false, lookup)(ctx, "tcp", "img.example.test:8443")
	if err != nil {
		t.Fatal(err)
	}
	// The guard resolves once and returns the concrete validated address, so the
	// caller cannot hand the hostname to a resolver a second time.
	if got != "93.184.216.34:8443" {
		t.Fatalf("guard returned %q, want the validated address", got)
	}
	mixed := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{public, private}, nil
	}
	if _, err := guardDial(false, mixed)(ctx, "tcp", "img.example.test:443"); err == nil {
		t.Fatal("guard accepted a host that also resolves to a private address")
	}
}
