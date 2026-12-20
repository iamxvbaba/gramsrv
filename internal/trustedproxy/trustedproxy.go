// Package trustedproxy resolves the client IP for HTTP rate limiting and
// logging behind a reverse proxy. Forwarding headers are honored only when the
// immediate peer is loopback or belongs to an explicitly configured proxy CIDR;
// directly reachable clients cannot spoof their address.
package trustedproxy

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

var loopbackPrefixes = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
}

// Policy is a set of trusted reverse-proxy addresses. The zero value trusts
// loopback peers only, which preserves the local-nginx deployment default.
type Policy struct {
	prefixes []netip.Prefix
}

// New builds a policy that always trusts loopback plus the supplied extra CIDRs.
func New(extraCIDRs []string) (Policy, error) {
	prefixes := append([]netip.Prefix(nil), loopbackPrefixes...)
	for _, raw := range extraCIDRs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return Policy{}, fmt.Errorf("invalid trusted proxy CIDR %q: %w", raw, err)
		}
		prefixes = append(prefixes, unmapPrefix(prefix.Masked()))
	}
	return Policy{prefixes: prefixes}, nil
}

// unmapPrefix rewrites an IPv4-mapped IPv6 CIDR (::ffff:a.b.c.d/n, n >= 96)
// as its IPv4 form. Trusts and ClientIP unmap every peer before the check, so
// a mapped prefix would otherwise never match any address.
func unmapPrefix(prefix netip.Prefix) netip.Prefix {
	if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
		return netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
	}
	return prefix
}

func (p Policy) effectivePrefixes() []netip.Prefix {
	if len(p.prefixes) == 0 {
		return loopbackPrefixes
	}
	return p.prefixes
}

// Trusts reports whether addr is an allowed proxy peer.
func (p Policy) Trusts(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, prefix := range p.effectivePrefixes() {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ClientIP returns the best-effort client address for r. Only a trusted peer's
// X-Forwarded-For / X-Real-IP headers are considered; within X-Forwarded-For
// the rightmost untrusted address is selected.
func (p Policy) ClientIP(r *http.Request) string {
	peerRaw := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peerRaw); err == nil {
		peerRaw = host
	}
	peer, ok := parseIP(peerRaw)
	if !ok {
		return peerRaw
	}
	if !p.Trusts(peer) {
		return peer.String()
	}
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		candidate := peer
		for i := len(parts) - 1; i >= 0; i-- {
			ip, ok := parseIP(strings.TrimSpace(parts[i]))
			if !ok {
				continue
			}
			candidate = ip
			if !p.Trusts(ip) {
				return ip.String()
			}
		}
		if candidate.IsValid() {
			peer = candidate
		}
		// When the proxy supplied X-Forwarded-For, do not let a client-supplied
		// X-Real-IP header override the resolved chain; only use X-Real-IP as a
		// fallback for proxies configured with that header alone.
		return peer.String()
	}
	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		if ip, ok := parseIP(realIP); ok {
			return ip.String()
		}
	}
	return peer.String()
}

func parseIP(raw string) (netip.Addr, bool) {
	raw = strings.TrimSpace(strings.Trim(raw, "[]"))
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = strings.Trim(host, "[]")
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}
