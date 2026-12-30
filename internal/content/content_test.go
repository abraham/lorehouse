// SPDX-License-Identifier: MIT

package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/titleindex"
	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

const (
	knotsOld = "knots_en_maxi_2026-07"
	knotsNew = "knots_en_maxi_2026-10"
	noeuds   = "noeuds_fr_maxi_2026-10"
)

type env struct {
	t       *testing.T
	svc     *Service
	h       http.Handler
	raws    atomic.Int32
	ready   atomic.Bool
	indexes map[string]*titleindex.Index
}

func (e *env) Get(name string) *titleindex.Index { return e.indexes[name] }

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, indexes: map[string]*titleindex.Index{}}
	e.ready.Store(true)
	article, err := os.ReadFile("testdata/article.html")
	if err != nil {
		t.Fatal(err)
	}
	kiwixSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/kiwix/raw/"):
			e.raws.Add(1)
			rest := strings.TrimPrefix(p, "/kiwix/raw/")
			dated, path, _ := strings.Cut(rest, "/content/")
			switch path {
			case "Test_knot":
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write(article)
			case "Test_hitch": // a redirect entry
				http.Redirect(w, r, "/kiwix/content/"+dated+"/Test_knot", http.StatusFound)
			case "_assets_/abc/Test_knot.jpg":
				w.Header().Set("Content-Type", "image/jpeg")
			default:
				http.NotFound(w, r)
			}
		case p == "/kiwix/search":
			q := r.URL.Query()
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:opensearch="http://a9.com/-/spec/opensearch/1.1/"><channel>
<opensearch:totalResults>1234</opensearch:totalResults>
<item><title>Test knot</title><link>/kiwix/content/%s/Test_knot</link>
<description>...the &lt;b&gt;test&lt;/b&gt; knot &lt;img src=x onerror=alert(1)&gt;&lt;a href="https://evil.example"&gt;here&lt;/a&gt;...</description><wordCount>1,541</wordCount></item>
</channel></rss>`, q["books.name"][0])
		case p == "/kiwix/suggest":
			_, _ = io.WriteString(w, `[{"value":"Caulker&apos;s knot","label":"x","kind":"path","path":"Caulker&apos;s_knot"},
				{"value":"knot ","label":"containing","kind":"pattern"}]`)
		case p == "/kiwix/content/"+knotsNew: // a pack's own URL leads to its main page
			http.Redirect(w, r, "/kiwix/content/"+knotsNew+"/Test_knot", http.StatusFound)
		case p == "/kiwix/random":
			http.Redirect(w, r, "/kiwix/content/"+r.URL.Query().Get("content")+"/Test_knot", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(kiwixSrv.Close)

	dir := t.TempDir()
	zp := filepath.Join(dir, knotsNew+".zim")
	zimtest.Write(t, zp, []zimtest.Entry{
		{Path: "Test_knot", Title: "Test knot"},
		{Path: "Test_hitch", Title: "Test hitch", Redirect: "Test_knot"},
		{Path: "Bowline", Title: "Bowline"},
	}, zimtest.Options{UUID: [16]byte{9}})
	ip := filepath.Join(dir, knotsNew+".titles")
	if _, err := titleindex.Build(t.Context(), zp, ip, titleindex.BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	x, err := titleindex.Open(ip, zp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Close() })
	e.indexes[knotsNew] = x

	lib := &kiwix.Library{ZIMs: []kiwix.ZIM{
		{ID: "1", Path: "/data/zim/" + knotsOld + ".zim", Name: "knots_en", Title: "Knots", Language: "eng", Flavour: "maxi", Date: "2026-07-01", ArticleCount: 10, SizeBytes: 2048},
		{ID: "2", Path: "/data/zim/" + knotsNew + ".zim", Name: "knots_en", Title: "Knots", Language: "eng", Flavour: "maxi", Date: "2026-10-01",
			ArticleCount: 12, SizeBytes: 3072, Tags: "wikipedia;_category:wikipedia;_pictures:yes"},
		{ID: "3", Path: "/data/zim/" + noeuds + ".zim", Name: "noeuds_fr", Title: "Nœuds", Language: "fra", Flavour: "maxi", Date: "2026-10-02", ArticleCount: 5},
	}}
	cat := kiwix.NewCatalog(lib, nil)
	u, _ := url.Parse(kiwixSrv.URL)
	public, _ := url.Parse("https://lore.example")
	e.svc = New(Config{
		PublicURL: public, Kiwix: kiwix.NewClient(u.Host, nil), Ready: e.ready.Load,
		Catalog: func() *kiwix.Catalog { return cat }, Indexes: e, SearchLimit: 4,
		Log: slog.New(slog.DiscardHandler),
	})
	e.h = e.svc.Handler()
	return e
}

func (e *env) do(method, target string, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), method, target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

func (e *env) json(target string, want int, v any) *httptest.ResponseRecorder {
	e.t.Helper()
	w := e.do(http.MethodGet, target)
	if w.Code != want {
		e.t.Fatalf("GET %s = %d %s, want %d", target, w.Code, w.Body, want)
	}
	if v != nil {
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			e.t.Fatalf("GET %s: %v: %s", target, err, w.Body)
		}
	}
	return w
}

func TestPacks(t *testing.T) {
	e := newEnv(t)
	var res struct{ Packs []PackInfo }
	w := e.json("/api/v1/packs", 200, &res)
	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("no CORS header")
	}
	var got []string
	for _, p := range res.Packs {
		got = append(got, fmt.Sprintf("%s at %s index=%v", p.Pack, p.Version, p.TitleIndex))
	}
	want := []string{
		`knots_en_maxi at knots_en_maxi_2026-10 index=true`,
		`noeuds_fr_maxi at noeuds_fr_maxi_2026-10 index=false`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("packs:\n%s", strings.Join(got, "\n"))
	}
	if p := res.Packs[0]; p.SizeBytes != 3072 || len(p.Tags) != 1 || p.Tags[0] != "wikipedia" {
		t.Errorf("first pack = %+v", p)
	}
}

// A version that isn't its pack's primary edition is as good as not installed.
func TestOtherVersionsAreHidden(t *testing.T) {
	e := newEnv(t)
	for _, target := range []string{
		"/api/v1/article/" + knotsOld + "/Test_knot",
		"/api/v1/search?q=test&pack=" + knotsOld,
		"/api/v1/suggest?q=test&pack=" + knotsOld,
		"/api/v1/random?pack=" + knotsOld,
	} {
		e.json(target, 404, nil)
	}
}

func TestSuggest(t *testing.T) {
	e := newEnv(t)
	var res struct{ Results []Suggestion }
	e.json("/api/v1/suggest?q=test+hi&pack=knots_en_maxi", 200, &res)
	if len(res.Results) != 1 || res.Results[0].Title != "Test knot" || res.Results[0].RedirectFrom != "Test hitch" ||
		res.Results[0].URL != "/wiki/knots_en_maxi/Test_knot" {
		t.Errorf("indexed suggest = %+v", res.Results)
	}
	// noeuds has no index: kiwix-serve's suggestions, unescaped, without its "containing" entry.
	e.json("/api/v1/suggest?q=cau&pack="+noeuds, 200, &res)
	if len(res.Results) != 1 || res.Results[0].Title != "Caulker's knot" || res.Results[0].Path != "Caulker's_knot" {
		t.Errorf("fallback suggest = %+v", res.Results)
	}
	// Default: every pack.
	e.json("/api/v1/suggest?q=bowl", 200, &res)
	if len(res.Results) == 0 || res.Results[0].Pack != "knots_en_maxi" {
		t.Errorf("default packs = %+v", res.Results)
	}

	w := e.do(http.MethodGet, "/api/v1/suggest?format=opensearch&q=bowl&pack=knots_en_maxi")
	if w.Header().Get("Content-Type") != "application/x-suggestions+json" ||
		strings.TrimSpace(w.Body.String()) != `["bowl",["Bowline"],[""],["https://lore.example/wiki/knots_en_maxi/Bowline"]]` {
		t.Errorf("opensearch = %s %s", w.Header().Get("Content-Type"), w.Body)
	}
	e.json("/api/v1/suggest?q=", 400, nil)
	e.json("/api/v1/suggest?q=x&pack=nope", 404, nil)
	e.json("/api/v1/suggest?q=x&limit=many", 400, nil)
}

func TestSearch(t *testing.T) {
	e := newEnv(t)
	var res SearchResults
	e.json("/api/v1/search?q=test&lang=eng", 200, &res)
	if res.Total != 1234 || len(res.Results) != 1 {
		t.Fatalf("search = %+v", res)
	}
	if h := res.Results[0]; h.Pack != "knots_en_maxi" || h.Path != "Test_knot" || h.WordCount != 1541 || h.URL != "/wiki/knots_en_maxi/Test_knot" {
		t.Errorf("hit = %+v", h)
	}
	// Snippets keep kiwix-serve's <b> highlights and nothing else.
	if got := res.Results[0].Snippet; got != "...the <b>test</b> knot here..." {
		t.Errorf("snippet = %q", got)
	}
	var er struct{ Error string }
	e.json("/api/v1/search?q=test", 400, &er) // eng and fra packs
	if !strings.Contains(er.Error, "eng, fra") {
		t.Errorf("language error = %q", er.Error)
	}
	// However the pack is named, results link to it undated, so the links last.
	e.json("/api/v1/search?q=test&pack="+knotsNew, 200, &res)
	if h := res.Results[0]; h.Pack != "knots_en_maxi" || h.URL != "/wiki/knots_en_maxi/Test_knot" {
		t.Errorf("search by dated name = %+v", h)
	}
	e.svc.cfg.SearchLimit = 0
	e.json("/api/v1/search?q=test&pack=knots_en_maxi", 400, nil)
}

func TestArticle(t *testing.T) {
	e := newEnv(t)
	var a struct {
		ArticleResult
		HTML string `json:"html"`
	}
	w := e.json("/api/v1/article/knots_en_maxi/Test_hitch", 200, &a)
	if a.Title != "Test knot" || a.Path != "Test_knot" || a.RedirectedFrom != "Test_hitch" || a.Version != knotsNew {
		t.Errorf("article = %+v", a.ArticleResult)
	}
	if a.Lead != "The test knot is a made-up knot used in tests. It is tied with a rope's end.\n\nIt has a web page and a loop." {
		t.Errorf("lead = %q", a.Lead)
	}
	if fmt.Sprint(a.TOC) != "[{Tying Tying 2} {Variants Variants 3} {See_also See also 2}]" {
		t.Errorf("toc = %v", a.TOC)
	}
	if a.SourceURL != "https://en.wikipedia.org/wiki/?title=Test_knot&oldid=1" || a.License == nil ||
		a.License.Name != "Creative Commons Attribution-Share Alike 4.0" || !strings.HasPrefix(a.Attribution, "This page is issued from Wikipedia.") {
		t.Errorf("source %q license %+v attribution %q", a.SourceURL, a.License, a.Attribution)
	}
	for _, want := range []string{
		`href="/wiki/knots_en_maxi/Loop_knot"`,
		`href="/wiki/knots_en_maxi/Rope%27s_end"`,
		`href="/wiki/knots_en_maxi/Knot#Loops"`,
		`src="/kiwix/raw/knots_en_maxi_2026-10/content/_assets_/abc/Test_knot.jpg"`,
		`href="https://example.org/knots"`,
		`rel="nofollow noreferrer"`,
		`<h2 id="Tying">`,
	} {
		if !strings.Contains(a.HTML, want) {
			t.Errorf("html lacks %s", want)
		}
	}
	for _, bad := range []string{"<script", "evil", "<style", "onerror", "srcset", "javascript:", "navbox", "site menu", "Categories", "For other uses", "zim-footer"} {
		if strings.Contains(a.HTML, bad) {
			t.Errorf("html contains %q", bad)
		}
	}
	if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=60" {
		t.Errorf("pack Cache-Control = %q", cc)
	}

	// Dated: immutable, ETag, and served from the cache.
	before := e.raws.Load()
	w = e.do(http.MethodGet, "/api/v1/article/"+knotsNew+"/Test_knot")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("dated = %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	tag := w.Header().Get("ETag")
	if w := e.do(http.MethodGet, "/api/v1/article/"+knotsNew+"/Test_knot", "If-None-Match", `"x", W/`+tag); w.Code != http.StatusNotModified {
		t.Errorf("If-None-Match = %d", w.Code)
	}
	if n := e.raws.Load() - before; n != 1 {
		t.Errorf("kiwix-serve fetched %d times for two requests", n)
	}

	w = e.do(http.MethodGet, "/api/v1/article/"+knotsNew+"/Test_knot?format=markdown&section=Tying")
	md := w.Body.String()
	if w.Header().Get("Content-Type") != "text/markdown; charset=utf-8" || !strings.HasPrefix(md, "# Test knot\n\n## Tying") ||
		!strings.Contains(md, "### Variants") || strings.Contains(md, "See also") ||
		!strings.Contains(md, "Source: <https://en.wikipedia.org/wiki/?title=Test_knot&oldid=1>") {
		t.Errorf("markdown section:\n%s", md)
	}
	md = e.do(http.MethodGet, "/api/v1/article/knots_en_maxi/Test_knot?format=markdown").Body.String()
	if !strings.Contains(md, "(https://lore.example/wiki/knots_en_maxi/Loop_knot") || strings.Contains(md, "Test_knot.jpg") || strings.Contains(md, "[1]") {
		t.Errorf("markdown:\n%s", md)
	}
	w = e.do(http.MethodGet, "/api/v1/article/knots_en_maxi/Test_knot?format=html&section=See_also")
	if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.HasPrefix(w.Body.String(), `<section id="mwBA">`) {
		t.Errorf("html section = %s", w.Body)
	}

	e.json("/api/v1/article/knots_en_maxi/Test_knot?section=Nope", 404, nil)
	e.json("/api/v1/article/knots_en_maxi/Missing", 404, nil)
	e.json("/api/v1/article/knots_en_maxi/_assets_/abc/Test_knot.jpg", 404, nil)
	e.json("/api/v1/article/nope/Test_knot", 404, nil)
	e.json("/api/v1/article/knots_en_maxi/Test_knot?format=pdf", 400, nil)

	before = e.raws.Load()
	// Literal dot segments are cleaned (and redirected) by the router; encoded ones reach the handler.
	for _, p := range []string{"%2e%2e/%2e%2e/catalog", "a/%2E/b", "x/%2e%2e"} {
		e.json("/api/v1/article/knots_en_maxi/"+p, 400, nil)
	}
	if _, err := e.svc.Article(t.Context(), "knots_en_maxi", "../../catalog/v2/entries"); err == nil {
		t.Error("Article accepted a .. path")
	}
	if n := e.raws.Load() - before; n != 0 {
		t.Errorf("dot-segment paths reached kiwix-serve %d times", n)
	}
}

func TestRevalidationSkipsTheFetch(t *testing.T) {
	e := newEnv(t)
	tag := etag(knotsNew, "Test_hitch", "markdown", "")
	w := e.do(http.MethodGet, "/api/v1/article/knots_en_maxi/Test_hitch?format=markdown", "If-None-Match", tag)
	if w.Code != http.StatusNotModified || w.Header().Get("Cache-Control") != "public, max-age=60" {
		t.Errorf("revalidation = %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if n := e.raws.Load(); n != 0 {
		t.Errorf("a 304 fetched the article %d times", n)
	}
	if w := e.do(http.MethodGet, "/api/v1/article/knots_en_maxi/Missing", "If-None-Match", `"other"`); w.Code != 404 || w.Header().Get("ETag") != "" {
		t.Errorf("missing article = %d, ETag %q", w.Code, w.Header().Get("ETag"))
	}
}

func TestRandom(t *testing.T) {
	e := newEnv(t)
	var r RandomResult
	e.json("/api/v1/random?pack=knots_en_maxi", 200, &r)
	if r.Title != "Test knot" || r.Path != "Test_knot" || r.URL != "/wiki/knots_en_maxi/Test_knot" {
		t.Errorf("random = %+v", r)
	}
	e.json("/api/v1/random?pack="+noeuds, 200, &r)
	if r.Title != "Test knot" { // no index: the title comes from the path
		t.Errorf("random without index = %+v", r)
	}
}

func TestNotReady(t *testing.T) {
	e := newEnv(t)
	e.ready.Store(false)
	w := e.json("/api/v1/article/knots_en_maxi/Test_knot", 503, nil)
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	e.json("/api/v1/suggest?q=bowl&pack=knots_en_maxi", 200, nil) // the title index needs no kiwix-serve
	// noeuds has no index and kiwix-serve is down: it's skipped, not fatal.
	var res struct{ Results []Suggestion }
	e.json("/api/v1/suggest?q=bowl", 200, &res)
	if len(res.Results) != 1 || res.Results[0].Title != "Bowline" {
		t.Errorf("suggest across packs = %+v", res.Results)
	}
	e.json("/api/v1/suggest?q=bowl&pack="+noeuds, 503, nil) // no pack could answer
}

func TestCORSAndMisc(t *testing.T) {
	e := newEnv(t)
	w := e.do(http.MethodOptions, "/api/v1/article/knots_en_maxi/Test_knot")
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Headers") != "If-None-Match" {
		t.Errorf("preflight = %d %v", w.Code, w.Header())
	}
	if w := e.do(http.MethodPost, "/api/v1/packs"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", w.Code)
	}
	e.json("/api/v1/nothing", 404, nil)
	var spec map[string]any
	e.json("/api/v1/openapi.json", 200, &spec)
	if spec["openapi"] != "3.1.0" {
		t.Errorf("openapi = %v", spec["openapi"])
	}

	rec := httptest.NewRecorder()
	e.svc.OpenSearch(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/opensearch.xml", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `template="https://lore.example/search?q={searchTerms}"`) ||
		!strings.Contains(body, `template="https://lore.example/api/v1/suggest?format=opensearch&amp;q={searchTerms}"`) {
		t.Errorf("opensearch.xml:\n%s", body)
	}
}

// handlerTransport serves requests with a handler in memory, so a test can
// run in a synctest bubble, where a goroutine waiting on a socket would keep
// the fake clock from advancing.
type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

func TestArticleProcessingIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var inflight, peak, hits atomic.Int32
		kiwixSrv := handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			n := inflight.Add(1)
			defer inflight.Add(-1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			time.Sleep(20 * time.Millisecond) // a slow kiwix-serve, on the bubble's clock
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html><head><title>T</title></head><body><p>text</p></body></html>")
		})}
		cat := kiwix.NewCatalog(&kiwix.Library{ZIMs: []kiwix.ZIM{
			{ID: "2", Path: "/data/zim/" + knotsNew + ".zim", Name: "knots_en", Title: "Knots", Language: "eng", Flavour: "maxi", Date: "2026-10-01"},
		}}, nil)
		svc := New(Config{
			Kiwix: kiwix.NewClient("kiwix.test", &http.Client{Transport: kiwixSrv}), Ready: func() bool { return true }, MaxProcessing: 2,
			Catalog: func() *kiwix.Catalog { return cat }, Log: slog.New(slog.DiscardHandler),
		})

		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				if _, err := svc.Article(t.Context(), "knots_en_maxi", fmt.Sprintf("A%d", i)); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if got := peak.Load(); got != 2 {
			t.Errorf("peak concurrent fetches = %d, want 2", got)
		}

		// Requests for one article that queue behind each other share the first one's result.
		hits.Store(0)
		svc.work <- struct{}{}
		svc.work <- struct{}{}
		for range 4 {
			wg.Go(func() {
				if _, err := svc.Article(t.Context(), "knots_en_maxi", "Same"); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait() // all four are queued
		<-svc.work
		wg.Wait()
		<-svc.work
		if got := hits.Load(); got != 1 {
			t.Errorf("fetches for one article = %d, want 1", got)
		}

		// A request that gives up while queued returns at once.
		svc.work <- struct{}{}
		svc.work <- struct{}{}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		defer cancel()
		if _, err := svc.Article(ctx, "knots_en_maxi", "Queued"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("queued article after deadline: %v", err)
		}
	})
}

// The title shows above the article, so a heading in the content that repeats
// it is dropped: mwoffliner's mobile (Minerva) ZIMs open their content with a
// section-0 <h1> of the title, and generic pages repeat it too.
func TestTitleHeadingIsNotRepeated(t *testing.T) {
	for _, tc := range []struct{ name, page, title, want, gone string }{
		{
			name:  "mobile MediaWiki",
			page:  `<title>Classes:HornRodFX1</title><div class="mw-parser-output"><h1 class="section-heading" data-section-id="0"><span class="mw-headline">Classes:HornRodFX1</span></h1><p>Body</p></div>`,
			title: "Classes:HornRodFX1", want: "<p>Body</p>", gone: "<h1",
		},
		{
			name:  "MediaWiki heading that isn't the title",
			page:  `<h1 id="firstHeading">Knot</h1><div class="mw-parser-output"><h1>Knots in art</h1><p>Body</p></div>`,
			title: "Knot", want: "<h1>Knots in art</h1>",
		},
		{
			name:  "generic page",
			page:  `<title>Page</title><body><main><h1>Page heading</h1><p>Body</p></main></body>`,
			title: "Page", want: "<p>Body</p>", gone: "<h1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := process([]byte(tc.page), links{pack: "b", version: "b_2026-01", path: "P"})
			if err != nil {
				t.Fatal(err)
			}
			if a.Title != tc.title || !strings.Contains(a.HTML, tc.want) || (tc.gone != "" && strings.Contains(a.HTML, tc.gone)) {
				t.Errorf("title %q html %s", a.Title, a.HTML)
			}
			// These pages have no headings: toc is still a list (the reader reads its length).
			if b, _ := json.Marshal(a); !strings.Contains(string(b), `"toc":[]`) {
				t.Errorf("json = %s, want an empty toc list", b)
			}
		})
	}
}

// The footer's license link goes out unsanitized, so only http(s) links to a
// license host count, never a scheme or host that only mentions one.
func TestFooterLicenseURL(t *testing.T) {
	for href, want := range map[string]bool{
		"https://creativecommons.org/licenses/by-sa/4.0/": true,
		"http://www.gnu.org/licenses/fdl-1.3.html":        true,
		"javascript:alert(1)//creativecommons.org":        false,
		"data:text/html,gnu.org/licenses":                 false,
		"https://evil.example/creativecommons.org":        false,
		"https://creativecommons.org.evil.example/":       false,
		"https://www.gnu.org/philosophy/":                 false,
	} {
		page := `<div class="zim-footer">Under <a href="` + href + `">a license</a>.</div><div class="mw-parser-output"><p>Body</p></div>`
		a, err := process([]byte(page), links{pack: "b", version: "b_2026-01", path: "P"})
		if err != nil {
			t.Fatal(err)
		}
		if got := a.License != nil && a.License.URL == href; got != want {
			t.Errorf("%q: license %+v, want license %v", href, a.License, want)
		}
	}
}

func TestMainPage(t *testing.T) {
	e := newEnv(t)
	var a struct {
		ArticleResult
		HTML string `json:"html"`
	}
	e.json("/api/v1/article/knots_en_maxi/", 200, &a)
	if a.Title != "Test knot" || a.Path != "Test_knot" || a.RedirectedFrom != "" || a.URL != "/wiki/knots_en_maxi/Test_knot" {
		t.Errorf("main page = %+v", a.ArticleResult)
	}
	before := e.raws.Load()
	e.json("/api/v1/article/knots_en_maxi/", 200, nil)
	if n := e.raws.Load() - before; n != 0 {
		t.Errorf("the main page was fetched again %d times, want it cached", n)
	}
	e.json("/api/v1/article/"+noeuds+"/", 404, nil) // kiwix-serve has no main page for it
}
