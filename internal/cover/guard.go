package cover

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

var blockedPrefixes = []netip.Prefix{
	// "This network" and unspecified space.
	netip.MustParsePrefix("0.0.0.0/8"),
	// Shared address space (carrier-grade NAT).
	netip.MustParsePrefix("100.64.0.0/10"),
	// IETF protocol assignments.
	netip.MustParsePrefix("192.0.0.0/24"),
	// Benchmarking.
	netip.MustParsePrefix("198.18.0.0/15"),
	// Reserved for future use.
	netip.MustParsePrefix("240.0.0.0/4"),
	// IPv6 discard-only and translation prefixes.
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("64:ff9b::/96"),
}

// GuardTarget rejects URLs that must never be fetched by the cover proxy. It is
// used for the first request and for every redirect hop. A nil AllowPrivate
// means only globally routable addresses are accepted.
func GuardTarget(ctx context.Context, target *url.URL, allowPrivate bool) error {
	if target == nil {
		return errors.New("cover target is missing")
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return errors.New("cover target must be http or https")
	}
	if target.User != nil {
		return errors.New("cover target must not carry credentials")
	}
	host := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
	if host == "" {
		return errors.New("cover target host is missing")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		host == "local" || strings.HasSuffix(host, ".local") ||
		host == "internal" || strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".home.arpa") {
		return errors.New("cover target host is local")
	}
	if allowPrivate {
		return nil
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if !publicAddr(addr) {
			return errors.New("cover target address is not public")
		}
		return nil
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("cover target host cannot be resolved: %w", err)
	}
	if len(addresses) == 0 {
		return errors.New("cover target host has no address")
	}
	for _, addr := range addresses {
		if !publicAddr(addr) {
			return errors.New("cover target resolves to a non-public address")
		}
	}
	return nil
}

func publicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || !addr.IsGlobalUnicast() {
		return false
	}
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// URLGuard adapts GuardTarget to fetch.Request.URLGuard.
func URLGuard(allowPrivate bool) func(context.Context, *url.URL) error {
	return func(ctx context.Context, target *url.URL) error {
		return GuardTarget(ctx, target, allowPrivate)
	}
}

// GuardDial re-validates the address the transport is about to connect to.
// URLGuard runs before the request and on every redirect, but DNS can answer
// differently by the time the connection is opened. Checking the dial target
// closes that gap for direct and SOCKS connections; a route through an HTTP
// proxy is handled by the caller's explicit credential policy instead.
func GuardDial(allowPrivate bool) func(context.Context, string, string) error {
	return func(ctx context.Context, _, address string) error {
		if allowPrivate {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errors.New("cover dial address is invalid")
		}
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if host == "" {
			return errors.New("cover dial host is missing")
		}
		if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
			if !publicAddr(addr) {
				return errors.New("cover dial address is not public")
			}
			return nil
		}
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return fmt.Errorf("cover dial host cannot be resolved: %w", err)
		}
		if len(addresses) == 0 {
			return errors.New("cover dial host has no address")
		}
		for _, addr := range addresses {
			if !publicAddr(addr) {
				return errors.New("cover dial host resolves to a non-public address")
			}
		}
		return nil
	}
}
