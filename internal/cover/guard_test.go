package cover

import (
	"context"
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
		if err := guard(ctx, "tcp", address); err == nil {
			t.Fatalf("dial guard accepted %s", address)
		}
	}
	if err := guard(ctx, "tcp", "8.8.8.8:443"); err != nil {
		t.Fatalf("dial guard rejected a public address: %v", err)
	}
	if err := guard(ctx, "tcp", "not-an-address"); err == nil {
		t.Fatal("dial guard accepted a malformed address")
	}
	if err := GuardDial(true)(ctx, "tcp", "127.0.0.1:80"); err != nil {
		t.Fatalf("explicit private allowance was ignored: %v", err)
	}
}
