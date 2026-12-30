// SPDX-License-Identifier: MIT

package kiwix

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type seen struct {
	path, escaped, query, cookie, auth string
	hits                               int
}

func newTestProxy(t *testing.T, ready bool) (*Proxy, *seen) {
	t.Helper()
	got := &seen{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got = seen{r.URL.Path, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Get("Cookie"), r.Header.Get("Authorization"), got.hits + 1}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; sandbox allow-scripts allow-same-origin")
		w.Header().Set("Set-Cookie", "kiwix=1")
		w.Header().Set("Cache-Control", "max-age=3600, must-revalidate")
		switch {
		case strings.HasSuffix(r.URL.Path, ".svg"):
			w.Header().Set("Content-Type", "image/svg+xml")
		default:
			w.Header().Set("Content-Type", "text/html")
		}
		switch {
		case strings.Contains(r.URL.Path, "missing"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/kiwix/random"):
			w.Header().Set("Location", "/kiwix/content/x/A")
			w.WriteHeader(http.StatusFound)
		}
		_, _ = io.WriteString(w, "<html>ok</html>")
	}))
	t.Cleanup(up.Close)
	lib, err := ReadLibrary("testdata/library.opds")
	if err != nil {
		t.Fatal(err)
	}
	cat := NewCatalog(lib, nil)
	p := NewProxy(strings.TrimPrefix(up.URL, "http://"), func() bool { return ready },
		func() *Catalog { return cat }, slog.New(slog.DiscardHandler))
	return p, got
}

func do(t *testing.T, p http.Handler, method, target string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Security-Policy", "default-src 'none'") // as set by the middleware
	p.ServeHTTP(rec, req)
	return rec
}

func TestProxyAllowlist(t *testing.T) {
	p, _ := newTestProxy(t, true)
	for target, want := range map[string]int{
		"/kiwix/catalog/v2/root.xml":                             200,
		"/kiwix/search?pattern=x":                                200,
		"/kiwix/search/searchdescription.xml":                    200,
		"/kiwix/suggest?content=stackexchange_en_cooking&term=y": 200,
		"/kiwix/raw/wikipedia_en_knots_maxi_2026-10/x":           200,
		"/kiwix/content/wikipedia_en_knots_maxi/Bowline":         200,
		"/kiwix/random?content=stackexchange_en_cooking":         302,
		"/kiwix/skin/kiwix.css":                                  200,
		"/kiwix/":                                                404,
		"/kiwix":                                                 404,
		"/kiwix/viewer":                                          404,
		"/kiwix/viewer_settings.js":                              404,
		"/kiwix/catch/external?source=x":                         404,
		"/kiwix/nope":                                            404,
		"/kiwix/contentx/a":                                      404,
	} {
		if rec := do(t, p, "GET", target); rec.Code != want {
			t.Errorf("GET %s = %d, want %d", target, rec.Code, want)
		}
	}
	if rec := do(t, p, "POST", "/kiwix/search?pattern=x"); rec.Code != 405 {
		t.Errorf("POST = %d, want 405", rec.Code)
	}
}

func TestProxySandboxesEveryResponse(t *testing.T) {
	p, _ := newTestProxy(t, true)
	for _, target := range []string{"/kiwix/content/wikipedia_en_knots_maxi_2026-10/A", "/kiwix/raw/wikipedia_en_knots_maxi_2026-10/content/x.svg", "/kiwix/catalog/v2/entries"} {
		rec := do(t, p, "GET", target)
		csp := rec.Header().Values("Content-Security-Policy")
		if len(csp) != 1 || csp[0] != SandboxCSP {
			t.Errorf("%s: CSP = %q, want exactly the sandbox policy", target, csp)
		}
		if strings.Contains(csp[0], "allow-same-origin") {
			t.Errorf("%s: allow-same-origin present", target)
		}
		if rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("%s: upstream Set-Cookie forwarded", target)
		}
	}
}

func TestProxyStripsCredentials(t *testing.T) {
	p, got := newTestProxy(t, true)
	do(t, p, "GET", "/kiwix/catalog/v2/root.xml", "Cookie", "__Host-lorehouse_session=secret", "Authorization", "Bearer x")
	if got.cookie != "" || got.auth != "" {
		t.Errorf("forwarded cookie=%q auth=%q", got.cookie, got.auth)
	}
}

func TestProxyResolvesPacks(t *testing.T) {
	p, got := newTestProxy(t, true)

	rec := do(t, p, "GET", "/kiwix/content/wikipedia_en_knots_maxi/Caulker%27s_bowline%3F")
	if got.path != "/kiwix/content/wikipedia_en_knots_maxi_2026-10/Caulker's_bowline?" || !strings.HasSuffix(got.escaped, "/Caulker%27s_bowline%3F") {
		t.Errorf("pack path rewritten to %q (escaped %q)", got.path, got.escaped)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=60" {
		t.Errorf("pack Cache-Control = %q", cc)
	}

	rec = do(t, p, "GET", "/kiwix/raw/wikipedia_en_knots_maxi_2026-10/content/Bowline")
	if got.path != "/kiwix/raw/wikipedia_en_knots_maxi_2026-10/content/Bowline" {
		t.Errorf("dated path changed to %q", got.path)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("dated raw Cache-Control = %q", cc)
	}

	rec = do(t, p, "GET", "/kiwix/raw/wikipedia_en_knots_maxi/content/Bowline")
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=60" {
		t.Errorf("pack raw Cache-Control = %q", cc)
	}

	do(t, p, "GET", "/kiwix/search?books.name=wikipedia_en_knots_maxi&books.name=stackexchange_en_cooking&pattern=knot")
	if got.query != "books.name=wikipedia_en_knots_maxi_2026-10&books.name=stackexchange_en_cooking&pattern=knot" {
		t.Errorf("search query = %q", got.query)
	}
	do(t, p, "GET", "/kiwix/suggest?content=wikipedia_en_knots_maxi&term=bow")
	if got.query != "content=wikipedia_en_knots_maxi_2026-10&term=bow" {
		t.Errorf("suggest query = %q", got.query)
	}
	// kiwix-serve would search every version when none is named.
	do(t, p, "GET", "/kiwix/search?pattern=a+b")
	if got.query != "books.name=stackexchange_en_cooking&books.name=wikipedia_en_knots_maxi_2026-10&pattern=a+b" {
		t.Errorf("search of everything = %q", got.query)
	}
}

func TestProxyHidesVersionsThatArentPrimary(t *testing.T) {
	p, got := newTestProxy(t, true)
	for _, target := range []string{
		"/kiwix/content/wikipedia_en_knots_maxi_2026-07/Bowline",
		"/kiwix/content/wikipedia_en_knots_maxi_2026-07",
		"/kiwix/raw/wikipedia_en_knots_maxi_2026-07/content/Bowline",
		"/kiwix/raw/unknown/content/Bowline",
		"/kiwix/content",
		"/kiwix/search?pattern=x&books.name=wikipedia_en_knots_maxi_2026-07",
		"/kiwix/search?pattern=x&books.name=wikipedia_en_knots_maxi&content=wikipedia_en_knots_maxi_2026-07",
		"/kiwix/search?pattern=x&books.id=3a4fe0d0-0bd0-7583-ada8-c52d173ae44d",
		"/kiwix/search?pattern=x&books.filter.lang=eng",
		"/kiwix/suggest?content=wikipedia_en_knots_maxi_2026-07&term=x",
		"/kiwix/random?content=wikipedia_en_knots_maxi_2026-07",
	} {
		if rec := do(t, p, "GET", target); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	if got.hits != 0 {
		t.Errorf("upstream reached %d times", got.hits)
	}
}

func TestProxyNotReady(t *testing.T) {
	p, _ := newTestProxy(t, false)
	rec := do(t, p, "GET", "/kiwix/catalog/v2/root.xml")
	if rec.Code != 503 || rec.Header().Get("Retry-After") == "" {
		t.Errorf("not ready: %d Retry-After=%q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestProxyUpstreamDown(t *testing.T) {
	p := NewProxy("127.0.0.1:1", func() bool { return true }, func() *Catalog { return nil },
		slog.New(slog.DiscardHandler))
	if rec := do(t, p, "GET", "/kiwix/catalog/v2/root.xml"); rec.Code != 502 {
		t.Errorf("upstream down = %d, want 502", rec.Code)
	}
}

func TestProxyCacheHeadersOnlyForCacheableResponses(t *testing.T) {
	p, _ := newTestProxy(t, true)
	for target, want := range map[string]string{
		"/kiwix/random?content=wikipedia_en_knots_maxi":                 "no-store",
		"/kiwix/random?content=wikipedia_en_knots_maxi_2026-10":         "no-store",
		"/kiwix/content/wikipedia_en_knots_maxi/missing":                "max-age=3600, must-revalidate",
		"/kiwix/raw/wikipedia_en_knots_maxi_2026-10/content/missing":    "max-age=3600, must-revalidate",
		"/kiwix/content/wikipedia_en_knots_maxi/Bowline":                "public, max-age=60",
		"/kiwix/raw/wikipedia_en_knots_maxi_2026-10/content/Bowline":    "public, max-age=31536000, immutable",
		"/kiwix/search?books.name=wikipedia_en_knots_maxi&pattern=knot": "public, max-age=60",
	} {
		if got := do(t, p, "GET", target).Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: Cache-Control = %q, want %q", target, got, want)
		}
	}
}

func TestProxyRejectsDotSegments(t *testing.T) {
	p, got := newTestProxy(t, true)
	for _, target := range []string{
		"/kiwix/raw/%2e%2e/viewer",
		"/kiwix/raw/%2E%2E/%2e%2e/viewer",
		"/kiwix/raw/..%2Fviewer",
		"/kiwix/content/wikipedia_en_knots_maxi/%2e/A",
		"/kiwix/raw/../viewer",
	} {
		if rec := do(t, p, "GET", target); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", target, rec.Code)
		}
	}
	if got.hits != 0 {
		t.Errorf("upstream reached %d times", got.hits)
	}
	if rec := do(t, p, "GET", "/kiwix/content/wikipedia_en_knots_maxi_2026-10/..."); rec.Code != http.StatusOK {
		t.Errorf("a path segment of three dots is a normal name, got %d", rec.Code)
	}
}
