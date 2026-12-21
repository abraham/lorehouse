// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/metrics"
)

type fixture struct {
	t          *testing.T
	h          http.Handler
	kiwixHits  int
	ready      bool
	kiwixPanic bool
	logs       bytes.Buffer // request log lines, debug level and up
}

func newFixture(t *testing.T, env map[string]string) *fixture {
	t.Helper()
	base := map[string]string{"PUBLIC_URL": "https://lorehouse.example.com", "TRUSTED_PROXIES": "172.18.0.0/16"}
	for k, v := range env {
		base[k] = v
	}
	cfg, err := config.Load(func(k string) string { return base[k] })
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t}
	ui := fstest.MapFS{
		"index.html":            {Data: []byte("<!doctype html><title>Lorehouse</title>")},
		"assets/app-1a2b.js":    {Data: []byte("console.log(1)")},
		"assets/app-1a2b.js.br": {Data: []byte("brotli")},
		"assets/app-1a2b.js.gz": {Data: []byte("gzip")},
		"favicon.ico":           {Data: []byte("ico")},
	}
	kiwix := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if f.kiwixPanic {
			panic("boom")
		}
		f.kiwixHits++
		_, _ = io.WriteString(w, "kiwix")
	})
	log := slog.New(slog.NewTextHandler(&f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	a, err := auth.New(t.Context(), auth.Config{PublicURL: cfg.PublicURL, Log: log}) // sign-in disabled
	if err != nil {
		t.Fatal(err)
	}
	f.h = New(Options{
		Config:  cfg,
		Auth:    a,
		Log:     log,
		Metrics: metrics.New(),
		Kiwix:   kiwix,
		Ready:   func() bool { return f.ready },
		UI:      ui,
		Content: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "content api")
		}),
		OpenSearch: func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<OpenSearchDescription") },
		MCP:        http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "mcp server") }),
	})
	return f
}

func (f *fixture) do(method, target string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(f.t.Context(), method, target, nil)
	req.RemoteAddr = "203.0.113.10:4000"
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "RemoteAddr" {
			req.RemoteAddr = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

// Every route is registered with the group that labels its logs and metrics
// and picks its rate limit and write deadline.
func TestRouteGroups(t *testing.T) {
	f := newFixture(t, nil)
	groupOf := regexp.MustCompile(`group=(\S+)`)
	for _, tc := range []struct {
		target, group string
		hdr           []string
	}{
		{"/healthz", groupHealth, nil},
		{"/kiwix/search?pattern=x", groupSearch, nil},
		{"/kiwix/random?content=b", groupSearch, nil},
		{"/kiwix/suggest?term=x", groupSuggest, nil},
		{"/kiwix/%73earch?pattern=x", groupSearch, nil}, // the mux matches unescaped segments
		{"/kiwix/raw/b/content/x.png", groupKiwixRaw, nil},
		{"/kiwix/content/b/A", groupKiwix, nil},
		{"/kiwix/searchx", groupKiwix, nil},
		{"/api/v1/search?q=x", groupSearch, nil},
		{"/api/v1/random", groupSearch, nil},
		{"/api/v1/suggest?q=x", groupSuggest, nil},
		{"/api/v1/article/b/A", groupArticle, nil},
		{"/api/v1/article/b/A", groupPrefetch, []string{"Purpose", "prefetch"}},
		{"/api/v1/collections", groupAPIContent, nil},
		{"/api/other", groupAPI, nil},
		{"/api/me", groupAPIMe, nil},
		{"/api/me/bookmarks", groupAPIMe, nil},
		{"/api/admin/status", groupAPIAdmin, nil},
		{"/auth/login", groupAuth, nil},
		{"/auth/nope", groupAuth, nil},
		{"/auth/backchannel-logout", groupBackchannel, nil},
		{"/mcp", groupMCP, nil},
		{"/assets/app-1a2b.js", groupAssets, nil},
		{"/", groupApp, nil},
		{"/wiki/b/A", groupApp, nil},
		{"/settings", groupApp, nil},
		{"/opensearch.xml", groupApp, nil},
		{"/kiwix/raw/../search", groupUnrouted, nil}, // the mux redirects to the clean path
	} {
		f.logs.Reset()
		f.do("GET", tc.target, tc.hdr...)
		m := groupOf.FindStringSubmatch(f.logs.String())
		if m == nil || m[1] != tc.group {
			t.Errorf("GET %s %v: group %v, want %s", tc.target, tc.hdr, m, tc.group)
		}
	}
}

func TestRoutes(t *testing.T) {
	f := newFixture(t, nil)
	f.ready = true
	for _, tc := range []struct {
		method, target string
		code           int
		body           string // substring
		kiwix          bool
	}{
		{"GET", "/", 200, "<title>Lorehouse", false},
		{"HEAD", "/", 200, "", false},
		{"GET", "/search?q=knots", 200, "<title>Lorehouse", false},
		{"GET", "/wiki/wikipedia_en_all_maxi/Bowline", 200, "<title>Lorehouse", false},
		{"GET", "/me", 503, "isn&#39;t configured", false}, // sign-in disabled in this fixture
		{"GET", "/me/bookmarks", 503, "", false},
		{"GET", "/settings", 503, "", false},
		{"GET", "/settings/packs", 503, "", false},
		{"GET", "/api/me", 503, `"sign_in_not_configured"`, false},
		{"GET", "/auth/login", 503, "", false},
		{"GET", "/auth/logout", 405, "", false},
		{"GET", "/settingsx", 404, "", false},
		{"GET", "/random", 404, "", false},
		{"GET", "/index.html", 404, "", false},
		{"GET", "/nope/deeper", 404, "", false},
		{"GET", "/favicon.ico", 200, "ico", false},
		{"GET", "/assets/app-1a2b.js", 200, "console.log", false},
		{"GET", "/assets/missing.js", 404, "", false},
		{"GET", "/assets/app-1a2b.js.br", 404, "", false},
		{"GET", "/assets/../index.html", 307, "", false}, // ServeMux redirects to the cleaned path
		{"POST", "/", 405, "", false},
		{"GET", "/healthz", 200, `"ok"`, false},
		{"GET", "/readyz", 200, `"ready"`, false},
		{"POST", "/healthz", 405, "", false},
		{"GET", "/api/v1/collections", 200, "content api", false},
		{"GET", "/api/v2/collections", 404, `"not found"`, false},
		{"GET", "/opensearch.xml", 200, "<OpenSearchDescription", false},
		{"POST", "/opensearch.xml", 405, "", false},
		{"POST", "/mcp", 200, "mcp server", false},
		{"POST", "/mcp/x", 405, "", false}, // only /mcp itself; the SPA answers the rest
		{"GET", "/kiwix/catalog/v2/root.xml", 200, "kiwix", true},
		{"POST", "/kiwix/search", 200, "kiwix", true}, // the proxy itself rejects non-GET
		{"GET", "/kiwix", 404, "", false},
	} {
		before := f.kiwixHits
		rec := f.do(tc.method, tc.target)
		if rec.Code != tc.code {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.target, rec.Code, tc.code)
		}
		if tc.body != "" && !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("%s %s body %q lacks %q", tc.method, tc.target, rec.Body.String(), tc.body)
		}
		if hit := f.kiwixHits > before; hit != tc.kiwix {
			t.Errorf("%s %s reached kiwix = %v, want %v", tc.method, tc.target, hit, tc.kiwix)
		}
	}
}

func TestReadyz(t *testing.T) {
	f := newFixture(t, nil)
	if rec := f.do("GET", "/readyz"); rec.Code != 503 {
		t.Errorf("readyz before kiwix is up = %d, want 503", rec.Code)
	}
}

func TestStaticCaching(t *testing.T) {
	f := newFixture(t, nil)
	rec := f.do("GET", "/")
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("index Cache-Control = %q", cc)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src https://lorehouse.example.com/assets/;") ||
		!strings.Contains(csp, "style-src https://lorehouse.example.com/assets/;") || strings.Contains(csp, "script-src 'self'") {
		t.Errorf("index CSP = %q, want scripts and styles only from /assets/", csp)
	}
	etag := rec.Header().Get("ETag")
	if rec := f.do("GET", "/", "If-None-Match", etag); rec.Code != http.StatusNotModified {
		t.Errorf("revalidation = %d, want 304", rec.Code)
	}

	rec = f.do("GET", "/assets/app-1a2b.js", "Accept-Encoding", "gzip, deflate, br")
	if rec.Header().Get("Content-Encoding") != "br" || rec.Body.String() != "brotli" {
		t.Errorf("br: encoding %q body %q", rec.Header().Get("Content-Encoding"), rec.Body.String())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
		t.Errorf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || rec.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("asset headers: %v", rec.Header())
	}
	rec = f.do("GET", "/assets/app-1a2b.js", "Accept-Encoding", "br;q=0, gzip")
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("br;q=0 should fall back to gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	rec = f.do("GET", "/assets/app-1a2b.js")
	if rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != "console.log(1)" {
		t.Errorf("identity: %q %q", rec.Header().Get("Content-Encoding"), rec.Body.String())
	}
}

func TestSecurityHeaders(t *testing.T) {
	f := newFixture(t, nil)
	for _, target := range []string{"/", "/healthz", "/nope/x", "/api/x"} {
		rec := f.do("GET", target)
		h := rec.Header()
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") == "" || h.Get("Strict-Transport-Security") == "" {
			t.Errorf("%s missing security headers: %v", target, h)
		}
		if h.Get("Content-Security-Policy") == "" {
			t.Errorf("%s has no CSP", target)
		}
		if !strings.Contains(h.Get("Permissions-Policy"), "camera=()") || h.Get("Cross-Origin-Opener-Policy") != "same-origin" {
			t.Errorf("%s missing Permissions-Policy or COOP: %v", target, h)
		}
	}
	local := newFixture(t, map[string]string{"PUBLIC_URL": "http://localhost:5173"})
	if local.do("GET", "/").Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS must not be sent for an http PUBLIC_URL")
	}
}

func TestRateLimitPerClientIP(t *testing.T) {
	f := newFixture(t, map[string]string{"SEARCH_RATE": "6"}) // burst 5
	viaProxy := func(client string) []string {
		return []string{"RemoteAddr", "172.18.0.2:5000", "X-Forwarded-For", client}
	}
	for i := range 5 {
		if rec := f.do("GET", "/kiwix/search?pattern=x", viaProxy("198.51.100.1")...); rec.Code != 200 {
			t.Fatalf("request %d = %d", i, rec.Code)
		}
	}
	// The API's search and random share the bucket with kiwix-serve's.
	rec := f.do("GET", "/api/v1/random", viaProxy("198.51.100.1")...)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("6th request = %d Retry-After=%q, want 429", rec.Code, rec.Header().Get("Retry-After"))
	}
	if rec := f.do("GET", "/kiwix/search?pattern=x", viaProxy("198.51.100.2")...); rec.Code != 200 {
		t.Errorf("another client behind the proxy = %d, want 200", rec.Code)
	}
	if rec := f.do("GET", "/api/v1/suggest?q=x", viaProxy("198.51.100.1")...); rec.Code != 200 {
		t.Errorf("suggest has its own bucket, got %d", rec.Code)
	}

	// An untrusted peer can't escape its bucket by spoofing X-Forwarded-For.
	for i := range 5 {
		f.do("GET", "/kiwix/search", "X-Forwarded-For", "10.9.9."+string(rune('0'+i)))
	}
	if rec := f.do("GET", "/kiwix/search", "X-Forwarded-For", "10.9.9.9"); rec.Code != 429 {
		t.Errorf("spoofed X-Forwarded-For from an untrusted peer = %d, want 429", rec.Code)
	}
}

// Every request counts against REQUEST_RATE, whatever it asks for: health
// checks, assets, the app, the API, and paths the mux answers itself.
func TestEveryRequestIsRateLimited(t *testing.T) {
	f := newFixture(t, map[string]string{"REQUEST_RATE": "6"}) // burst 5
	for i, target := range []string{"/healthz", "/assets/app.js", "/api/v1/collections", "/collections", "/kiwix/raw/b/content/x"} {
		if rec := f.do("GET", target); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d (%s) was rate limited", i, target)
		}
	}
	rec := f.do("GET", "/opensearch.xml")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("6th request = %d Retry-After=%q headers %v, want 429 with security headers",
			rec.Code, rec.Header().Get("Retry-After"), rec.Header())
	}
	if rec := f.do("GET", "/healthz", "RemoteAddr", "198.51.100.7:1234"); rec.Code != http.StatusOK {
		t.Errorf("another client = %d, want 200", rec.Code)
	}
}

func TestArticleRateLimit(t *testing.T) {
	f := newFixture(t, map[string]string{"ARTICLE_RATE": "6"}) // burst 5
	for i := range 5 {
		if rec := f.do("GET", "/api/v1/article/b/A"); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("article %d was rate limited", i)
		}
	}
	if rec := f.do("GET", "/api/v1/article/b/A"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("6th article = %d, want 429", rec.Code)
	}
	// Hover prefetches have their own bucket: a reader who has hovered over many
	// links can still open one, and prefetching goes on after a burst of clicks.
	prefetch := []string{"Purpose", "prefetch"}
	for i := range 5 {
		if rec := f.do("GET", "/api/v1/article/b/P", prefetch...); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("prefetch %d was rate limited by clicks", i)
		}
	}
	if rec := f.do("GET", "/api/v1/article/b/P", prefetch...); rec.Code != http.StatusTooManyRequests {
		t.Errorf("6th prefetch = %d, want 429", rec.Code)
	}
	other := newFixture(t, map[string]string{"ARTICLE_RATE": "6"})
	for range 6 {
		other.do("GET", "/api/v1/article/b/P", prefetch...)
	}
	if rec := other.do("GET", "/api/v1/article/b/A"); rec.Code == http.StatusTooManyRequests {
		t.Error("prefetches used up the allowance for clicks")
	}
	// The original view isn't cleaned by Lorehouse, so it isn't in this bucket.
	if rec := f.do("GET", "/kiwix/content/b/A"); rec.Code == http.StatusTooManyRequests {
		t.Errorf("original view shares the article limit")
	}
}

func TestBodyLimit(t *testing.T) {
	var read error
	h := bodyLimitMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, read = io.Copy(io.Discard, r.Body)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/x", strings.NewReader(strings.Repeat("x", maxBody+1))))
	var mbe *http.MaxBytesError
	if !errors.As(read, &mbe) {
		t.Errorf("reading an oversized body: %v, want MaxBytesError", read)
	}
}

// Back-channel logout has no sign-in limit; only the generous one every request has.
func TestBackchannelLogoutSkipsTheSignInLimit(t *testing.T) {
	f := newFixture(t, nil) // AUTH_RATE default: 30/min, burst 5
	for i := range 20 {
		if rec := f.do("POST", "/auth/backchannel-logout"); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("back-channel call %d was rate limited", i)
		}
	}
	for range 5 {
		f.do("GET", "/auth/login")
	}
	if rec := f.do("GET", "/auth/login"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("sign-in still needs its limit, got %d", rec.Code)
	}
}

func TestRecover(t *testing.T) {
	f := newFixture(t, nil)
	f.kiwixPanic = true
	if rec := f.do("GET", "/kiwix/catalog/v2/root.xml"); rec.Code != 500 {
		t.Errorf("panic = %d, want 500", rec.Code)
	}
}

func TestAccepts(t *testing.T) {
	for _, tc := range []struct {
		header, token string
		want          bool
	}{
		{"gzip, br", "br", true},
		{"br;q=0", "br", false},
		{"br;q=0.5", "br", true},
		{"BR", "br", true},
		{"gzip", "br", false},
		{"", "gzip", false},
	} {
		if got := accepts(tc.header, tc.token); got != tc.want {
			t.Errorf("accepts(%q, %q) = %v", tc.header, tc.token, got)
		}
	}
}
