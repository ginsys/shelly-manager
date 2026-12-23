package security

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

type clientIPKey struct{}

// ClientIPMiddleware decides the client address of each request once and stores it for ClientIP.
//
// The client address is the connection's address. Proxy headers count only when useProxyHeaders is
// set and the connection comes from a trusted proxy (an IP address or a CIDR range; any other entry
// is ignored). The address is then the right-most X-Forwarded-For entry that is no trusted proxy,
// or X-Real-IP when the request has no X-Forwarded-For at all.
func ClientIPMiddleware(useProxyHeaders bool, trustedProxies []string) func(http.Handler) http.Handler {
	var trusted []netip.Prefix
	if useProxyHeaders {
		for _, entry := range trustedProxies {
			if prefix, ok := parseProxy(entry); ok {
				trusted = append(trusted, prefix)
			}
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), clientIPKey{}, forwardedIP(r, trusted))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// InvalidTrustedProxies returns the entries ClientIPMiddleware ignores, so that a start can say so.
func InvalidTrustedProxies(entries []string) []string {
	var invalid []string
	for _, entry := range entries {
		if _, ok := parseProxy(entry); !ok {
			invalid = append(invalid, entry)
		}
	}
	return invalid
}

// parseProxy reads one trusted proxy entry: an IP address or a CIDR range.
func parseProxy(entry string) (netip.Prefix, bool) {
	entry = strings.TrimSpace(entry)
	if prefix, err := netip.ParsePrefix(entry); err == nil {
		return unmapPrefix(prefix), true
	}
	if ip, ok := parseIP(entry); ok {
		return netip.PrefixFrom(ip, ip.BitLen()), true
	}
	return netip.Prefix{}, false
}

// ClientIP returns the address ClientIPMiddleware decided for r, or the connection's address when
// that middleware did not run. It never reads a header itself.
func ClientIP(r *http.Request) string {
	if ip, ok := r.Context().Value(clientIPKey{}).(string); ok {
		return ip
	}
	return connectionIP(r)
}

func forwardedIP(r *http.Request, trusted []netip.Prefix) string {
	conn := connectionIP(r)
	if peer, ok := parseIP(conn); !ok || !contains(trusted, peer) {
		return conn
	}

	lines := r.Header.Values("X-Forwarded-For")
	if len(lines) == 0 {
		if ip, ok := parseIP(r.Header.Get("X-Real-IP")); ok {
			return ip.String()
		}
		return conn
	}

	// Each proxy appends the address it saw, so only the right end is written by a proxy we trust.
	// An entry that is no address ends the walk: what stands left of it may be the caller's text.
	entries := strings.Split(strings.Join(lines, ","), ",")
	for i := len(entries) - 1; i >= 0; i-- {
		ip, ok := parseIP(entries[i])
		if !ok {
			break
		}
		if !contains(trusted, ip) {
			return ip.String()
		}
	}
	return conn
}

func connectionIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func parseIP(s string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(strings.TrimSpace(s))
	return ip.Unmap().WithZone(""), err == nil
}

// unmapPrefix writes an IPv4-mapped range as the IPv4 range it names, the form parseIP returns.
func unmapPrefix(p netip.Prefix) netip.Prefix {
	if addr := p.Addr(); addr.Is4In6() && p.Bits() >= 96 {
		return netip.PrefixFrom(addr.Unmap(), p.Bits()-96)
	}
	return p
}

func contains(prefixes []netip.Prefix, ip netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
