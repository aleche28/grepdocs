package middleware

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// ClientIP sets the request's RemoteAddr to the client's IP address, without a port, for every
// handler and middleware after it: the request log, and later the per-IP rate limit (#64). It
// must come before them in the chain.
//
// X-Forwarded-For is client-controlled, so it is read only on connections from an address in
// trusted (see clientIP); with trusted empty it is never read. chi's middleware.RealIP is not
// used: it trusts the header from anyone. A RemoteAddr that is not an IP address (a Unix socket)
// is left as it is.
func ClientIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	trusted = unmapPrefixes(trusted)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			remote, ok := parseAddr(r.RemoteAddr)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			// a shallow copy rather than changing the caller's request, as WithContext does
			r2 := *r
			r2.RemoteAddr = clientIP(remote, r.Header, trusted).String()
			next.ServeHTTP(w, &r2)
		})
	}
}

// clientIP returns remote unless it is a trusted proxy. Then it walks the X-Forwarded-For entries
// from the right, each one the address a trusted proxy got the request from, and stops at the
// first address that is not a trusted proxy: everything left of it may be forged. When every
// address is trusted, the client is the left-most one. A malformed entry, which no trusted proxy
// writes, stops the walk at the trusted proxy right of it.
func clientIP(remote netip.Addr, header http.Header, trusted []netip.Prefix) netip.Addr {
	client := remote
	if !isTrusted(client, trusted) {
		return client
	}
	// the header's lines, in order, are together one comma-separated list
	for _, line := range slices.Backward(header.Values("X-Forwarded-For")) {
		for _, entry := range slices.Backward(strings.Split(line, ",")) {
			addr, ok := parseAddr(strings.TrimSpace(entry))
			if !ok {
				return client
			}
			client = addr
			if !isTrusted(client, trusted) {
				return client
			}
		}
	}
	return client
}

func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// unmapPrefixes returns trusted with IPv4-mapped ranges (::ffff:10.0.0.0/104) as IPv4 ranges:
// parseAddr unmaps addresses, which such a range would otherwise never contain
func unmapPrefixes(trusted []netip.Prefix) []netip.Prefix {
	unmapped := make([]netip.Prefix, len(trusted))
	for i, p := range trusted {
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		unmapped[i] = p
	}
	return unmapped
}

// parseAddr parses an IP address, with or without a port (RemoteAddr always has one, and some
// proxies add one to X-Forwarded-For). IPv4-mapped IPv6 addresses become IPv4, so a trusted IPv4
// range matches them on a dual-stack listener. The zone is dropped: it is free text, and a client
// could vary it to look like a new address to a per-IP limit.
func parseAddr(s string) (netip.Addr, bool) {
	// with the port first: it is how every RemoteAddr is, and a failed parse allocates its error
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap().WithZone(""), true
}
