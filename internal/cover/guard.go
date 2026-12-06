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
	return GuardTargetWithLookup(ctx, target, allowPrivate, nil)
}

// GuardTargetWithLookup is GuardTarget with a deployment-selected resolver.
// Redirect hops use the same lookup, so a proxy DNS answer cannot be replaced by
// the system resolver on any hop. A nil lookup keeps the system resolver.
func GuardTargetWithLookup(ctx context.Context, target *url.URL, allowPrivate bool, lookup IPLookup) error {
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
	addresses, err := lookupAddresses(ctx, lookup, host)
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
	return URLGuardWithLookup(allowPrivate, nil)
}

// URLGuardWithLookup is URLGuard with a deployment-selected resolver.
func URLGuardWithLookup(allowPrivate bool, lookup IPLookup) func(context.Context, *url.URL) error {
	return func(ctx context.Context, target *url.URL) error {
		return GuardTargetWithLookup(ctx, target, allowPrivate, lookup)
	}
}

// GuardDial validates the address the transport is about to connect to and
// returns the concrete address that dialing must use. URLGuard runs before the
// request and on every redirect, but DNS can answer differently by the time the
// connection is opened. Resolving once here and handing the validated address
// back to the dialer closes that gap for direct connections: the address that
// passed the policy is the address actually dialed, while the URL host and TLS
// server name remain unchanged. A route through an HTTP proxy cannot verify the
// target and is refused by the fetcher unless the caller explicitly opts in.
func GuardDial(allowPrivate bool) func(context.Context, string, string) (string, error) {
	return GuardDialWithLookup(allowPrivate, nil)
}

// GuardDialWithLookup is GuardDial with a deployment-selected resolver. The
// concrete address it returns is also the address the verified proxy tunnel
// names in CONNECT, so the validated answer, not a proxy-side re-resolution, is
// the actual tunnel destination.
func GuardDialWithLookup(allowPrivate bool, lookup IPLookup) func(context.Context, string, string) (string, error) {
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	return guardDial(allowPrivate, lookup)
}

func lookupAddresses(ctx context.Context, lookup IPLookup, host string) ([]netip.Addr, error) {
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	return lookup(ctx, "ip", host)
}

func guardDial(allowPrivate bool, lookup func(context.Context, string, string) ([]netip.Addr, error)) func(context.Context, string, string) (string, error) {
	return func(ctx context.Context, _, address string) (string, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return "", errors.New("cover dial address is invalid")
		}
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if host == "" {
			return "", errors.New("cover dial host is missing")
		}
		if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
			addr = addr.Unmap()
			if !allowPrivate && !publicAddr(addr) {
				return "", errors.New("cover dial address is not public")
			}
			return net.JoinHostPort(addr.String(), port), nil
		}
		addresses, err := lookup(ctx, "ip", host)
		if err != nil {
			return "", fmt.Errorf("cover dial host cannot be resolved: %w", err)
		}
		chosen := netip.Addr{}
		for _, addr := range addresses {
			addr = addr.Unmap()
			if !addr.IsValid() {
				continue
			}
			// Every answer must satisfy the policy even though only one is
			// dialed, so a host that resolves to a public and a private address
			// cannot be used to smuggle the private one past the guard.
			if !allowPrivate && !publicAddr(addr) {
				return "", errors.New("cover dial host resolves to a non-public address")
			}
			if !chosen.IsValid() || (!chosen.Is4() && addr.Is4()) {
				// Prefer an IPv4 answer when both families exist; the previous
				// hostname dial let the standard dialer's address selection do
				// that, and one validated address must not make the request
				// depend on an unavailable IPv6 route.
				chosen = addr
			}
		}
		if !chosen.IsValid() {
			return "", errors.New("cover dial host has no address")
		}
		return net.JoinHostPort(chosen.String(), port), nil
	}
}
