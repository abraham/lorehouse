// SPDX-License-Identifier: MIT

package realip

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	r := New([]netip.Prefix{netip.MustParsePrefix("172.18.0.0/16"), netip.MustParsePrefix("fd00::/8")})
	for _, tc := range []struct {
		name, peer string
		xff        []string
		want       string
	}{
		{"untrusted peer ignores spoofed header", "203.0.113.9:5000", []string{"1.2.3.4"}, "203.0.113.9"},
		{"trusted peer, single hop", "172.18.0.2:5000", []string{"198.51.100.7"}, "198.51.100.7"},
		{"right-most untrusted wins over client-supplied entries", "172.18.0.2:5000", []string{"6.6.6.6, 198.51.100.7"}, "198.51.100.7"},
		{"skips trusted hops", "172.18.0.2:5000", []string{"198.51.100.7, 172.18.0.9"}, "198.51.100.7"},
		{"multiple header lines", "172.18.0.2:5000", []string{"6.6.6.6", "198.51.100.7"}, "198.51.100.7"},
		{"no header falls back to peer", "172.18.0.2:5000", nil, "172.18.0.2"},
		{"all trusted gives left-most", "172.18.0.2:5000", []string{"172.18.0.5, 172.18.0.9"}, "172.18.0.5"},
		{"malformed entry stops the walk", "172.18.0.2:5000", []string{"198.51.100.7, garbage, 172.18.0.9"}, "172.18.0.9"},
		{"ipv6 peer and entry with port", "[fd00::1]:443", []string{"[2001:db8::5]:1234"}, "2001:db8::5"},
		{"ipv4-mapped peer", "[::ffff:172.18.0.2]:80", []string{"198.51.100.7"}, "198.51.100.7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			req.RemoteAddr = tc.peer
			for _, h := range tc.xff {
				req.Header.Add("X-Forwarded-For", h)
			}
			if got := r.ClientIP(req).String(); got != tc.want {
				t.Errorf("ClientIP = %s, want %s", got, tc.want)
			}
		})
	}
}
