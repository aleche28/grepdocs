package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	proxies := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("::1/128"),
	}

	tests := []struct {
		name    string
		remote  string
		xff     []string // X-Forwarded-For lines, in order
		trusted []netip.Prefix
		want    string
	}{
		{name: "no proxy: the port is dropped", remote: "203.0.113.7:51000", want: "203.0.113.7"},
		{name: "no trusted proxy: a spoofed header is ignored", remote: "203.0.113.7:51000", xff: []string{"198.51.100.1"}, want: "203.0.113.7"},
		{name: "untrusted connection: the header is ignored", remote: "203.0.113.7:51000", xff: []string{"198.51.100.1"}, trusted: proxies, want: "203.0.113.7"},
		{name: "trusted proxy", remote: "10.0.0.1:51000", xff: []string{"198.51.100.1"}, trusted: proxies, want: "198.51.100.1"},
		{name: "trusted proxy without the header", remote: "10.0.0.1:51000", trusted: proxies, want: "10.0.0.1"},
		{name: "trusted proxy with an empty header", remote: "10.0.0.1:51000", xff: []string{""}, trusted: proxies, want: "10.0.0.1"},
		{name: "chain of trusted proxies", remote: "10.0.0.1:51000", xff: []string{"198.51.100.1, 10.0.0.2"}, trusted: proxies, want: "198.51.100.1"},
		{name: "forged entries left of the client are ignored", remote: "10.0.0.1:51000", xff: []string{"192.0.2.66, 198.51.100.1"}, trusted: proxies, want: "198.51.100.1"},
		{name: "forged trusted entry left of the client is ignored", remote: "10.0.0.1:51000", xff: []string{"10.9.9.9, 198.51.100.1"}, trusted: proxies, want: "198.51.100.1"},
		{name: "every address trusted: the left-most", remote: "10.0.0.1:51000", xff: []string{"10.0.0.3, 10.0.0.2"}, trusted: proxies, want: "10.0.0.3"},
		{name: "several header lines: the last is the right-most", remote: "10.0.0.1:51000", xff: []string{"192.0.2.66", "198.51.100.1, 10.0.0.2"}, trusted: proxies, want: "198.51.100.1"},
		{name: "several header lines walked across", remote: "10.0.0.1:51000", xff: []string{"198.51.100.1", "10.0.0.2"}, trusted: proxies, want: "198.51.100.1"},
		{name: "malformed entry: the last trusted proxy", remote: "10.0.0.1:51000", xff: []string{"198.51.100.1, not-an-ip"}, trusted: proxies, want: "10.0.0.1"},
		{name: "malformed entry after a trusted one", remote: "10.0.0.1:51000", xff: []string{"not-an-ip, 10.0.0.2"}, trusted: proxies, want: "10.0.0.2"},
		{name: "empty entry is malformed", remote: "10.0.0.1:51000", xff: []string{"198.51.100.1,,10.0.0.2"}, trusted: proxies, want: "10.0.0.2"},
		{name: "entry with a port", remote: "10.0.0.1:51000", xff: []string{"198.51.100.1:4711"}, trusted: proxies, want: "198.51.100.1"},
		{name: "IPv6 proxy and client", remote: "[::1]:51000", xff: []string{"2001:db8::1"}, trusted: proxies, want: "2001:db8::1"},
		{name: "IPv6 entry with a port", remote: "[::1]:51000", xff: []string{"[2001:db8::1]:4711"}, trusted: proxies, want: "2001:db8::1"},
		{name: "zone dropped", remote: "[::1]:51000", xff: []string{"fe80::1%eth0"}, trusted: proxies, want: "fe80::1"},
		{name: "IPv4-mapped connection matches an IPv4 range", remote: "[::ffff:10.0.0.1]:51000", xff: []string{"198.51.100.1"}, trusted: proxies, want: "198.51.100.1"},
		{name: "IPv4-mapped range matches an IPv4 connection", remote: "10.0.0.1:51000", xff: []string{"198.51.100.1"}, trusted: []netip.Prefix{netip.MustParsePrefix("::ffff:10.0.0.0/104")}, want: "198.51.100.1"},
		{name: "IPv4-mapped entry shown as IPv4", remote: "10.0.0.1:51000", xff: []string{"::ffff:198.51.100.1"}, trusted: proxies, want: "198.51.100.1"},
		{name: "not an IP connection: left as it is", remote: "@", xff: []string{"198.51.100.1"}, trusted: proxies, want: "@"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			h := ClientIP(tc.trusted)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = r.RemoteAddr
			}))

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)

			if got != tc.want {
				t.Errorf("RemoteAddr = %q, want %q", got, tc.want)
			}
			if req.RemoteAddr != tc.remote {
				t.Errorf("caller's request changed: RemoteAddr = %q, want %q", req.RemoteAddr, tc.remote)
			}
		})
	}
}
