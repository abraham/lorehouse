// SPDX-License-Identifier: MIT

package mcp

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/abraham/lorehouse/internal/content"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/realip"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/titleindex"
	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

const (
	collection = "knots_en_maxi"
	dated      = collection + "_2026-10"
	public     = "https://lore.example"
	proxy      = "10.0.0.1"
)

type env struct {
	t        *testing.T
	h        *Handler
	srv      *httptest.Server
	settings atomic.Pointer[settings.MCP]
	hold     chan struct{} // when set, kiwix-serve's search waits for it
	searches atomic.Int32
}

type indexes map[string]*titleindex.Index

func (i indexes) Get(name string) *titleindex.Index { return i[name] }

func newEnv(t *testing.T, maxInflight int) *env {
	t.Helper()
	e := &env{t: t}
	e.setMCP(settings.MCP{Enabled: true, RatePerMin: 6000, ConcurrencyPerIP: 4})
	article, err := os.ReadFile("../content/testdata/article.html")
	if err != nil {
		t.Fatal(err)
	}
	// A long article, so get_article has to page.
	long := strings.Replace(string(article), "</section>", "<p>"+strings.Repeat("Lorem ipsum knot text. ", 200)+"</p></section>", 1)
	kiwixSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/content/Test_knot"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, long)
		case p == "/kiwix/search":
			e.searches.Add(1)
			if e.hold != nil {
				<-e.hold
			}
			_, _ = fmt.Fprintf(w, `<rss xmlns:opensearch="http://a9.com/-/spec/opensearch/1.1/"><channel>
<opensearch:totalResults>3</opensearch:totalResults>
<item><title>Test knot</title><link>/kiwix/content/%s/Test_knot</link>
<description>the &lt;b&gt;test&lt;/b&gt; knot &amp;amp; rope</description><wordCount>120</wordCount></item></channel></rss>`, dated)
		case p == "/kiwix/random":
			http.Redirect(w, r, "/kiwix/content/"+dated+"/Test_knot", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(kiwixSrv.Close)

	dir := t.TempDir()
	zp, ip := filepath.Join(dir, dated+".zim"), filepath.Join(dir, dated+".titles")
	zimtest.Write(t, zp, []zimtest.Entry{{Path: "Test_knot", Title: "Test knot"}, {Path: "Bowline", Title: "Bowline"}}, zimtest.Options{UUID: [16]byte{7}})
	if _, err := titleindex.Build(t.Context(), zp, ip, titleindex.BuildOptions{}); err != nil {
		t.Fatal(err)
	}
	x, err := titleindex.Open(ip, zp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Close() })
	cat := kiwix.NewCatalog(&kiwix.Library{Collections: []kiwix.Collection{
		{ID: "1", Path: zp, Name: "knots_en", Title: "Knots", Language: "eng", Date: "2026-10-01", ArticleCount: 12},
	}})
	u, _ := url.Parse(kiwixSrv.URL)
	pub, _ := url.Parse(public)
	log := slog.New(slog.DiscardHandler)
	svc := content.New(content.Config{PublicURL: pub, Kiwix: kiwix.NewClient(u.Host, nil), Ready: func() bool { return true },
		Catalog: func() *kiwix.Catalog { return cat }, Indexes: indexes{dated: x}, Log: log})
	e.h = New(Config{Content: svc, PublicURL: pub, Settings: func() settings.MCP { return *e.settings.Load() },
		MaxInflight: maxInflight, Version: "test", Log: log})
	// As in production: the client IP comes from X-Forwarded-For set by a trusted proxy.
	e.srv = httptest.NewServer(realip.New([]netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}).Middleware(e.h))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) setMCP(s settings.MCP) { e.settings.Store(&s) }

func (e *env) client() *sdk.ClientSession {
	e.t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	s, err := c.Connect(e.t.Context(), &sdk.StreamableClientTransport{Endpoint: e.srv.URL, MaxRetries: -1}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = s.Close() })
	return s
}

func (e *env) call(s *sdk.ClientSession, tool string, args map[string]any) (map[string]any, string) {
	e.t.Helper()
	res, err := s.CallTool(e.t.Context(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		e.t.Fatalf("%s: %v", tool, err)
	}
	text := res.Content[0].(*sdk.TextContent).Text
	if res.IsError {
		return nil, text
	}
	var out map[string]any
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	return out, text
}

type reply struct {
	StatusCode int
	Header     http.Header
	Body       string
}

// post sends a raw JSON-RPC message from a client IP.
func (e *env) post(ip, body string, hdr ...string) reply {
	e.t.Helper()
	req, _ := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.srv.URL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Forwarded-For", ip)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, resp.Header, string(b)}
}

const listCollections = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_collections","arguments":{}}}`

func TestToolsAreReadOnly(t *testing.T) {
	e := newEnv(t, 0)
	res, err := e.client().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		a := tool.Annotations
		if a == nil || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint || tool.InputSchema == nil {
			t.Errorf("%s annotations = %+v", tool.Name, a)
		}
	}
	if got := strings.Join(names, ","); got != "get_article,get_sections,get_summary,list_collections,random_article,search,suggest_titles" {
		t.Errorf("tools = %s", got)
	}
}

func TestTools(t *testing.T) {
	e := newEnv(t, 0)
	s := e.client()

	out, _ := e.call(s, "list_collections", nil)
	if b := out["collections"].([]any)[0].(map[string]any); b["collection"] != collection || b["version"] != dated || b["latest"] != true {
		t.Errorf("list_collections = %v", out)
	}

	out, _ = e.call(s, "suggest_titles", map[string]any{"prefix": "test"})
	if r := out["results"].([]any); len(r) != 1 || r[0].(map[string]any)["url"] != public+"/wiki/"+collection+"/Test_knot" {
		t.Errorf("suggest_titles = %v", out)
	}

	out, _ = e.call(s, "search", map[string]any{"query": "test"}) // default collection: the largest
	hit := out["results"].([]any)[0].(map[string]any)
	if out["collection"] != collection || out["total"] != 3.0 || hit["snippet"] != "the test knot & rope" || hit["path"] != "Test_knot" {
		t.Errorf("search = %v", out)
	}

	out, text := e.call(s, "get_summary", map[string]any{"collection": collection, "path": "Test_knot"})
	if !strings.HasPrefix(out["summary"].(string), "The test knot is a made-up knot") || out["license"] != "Creative Commons Attribution-Share Alike 4.0" ||
		out["source_url"] != "https://en.wikipedia.org/wiki/?title=Test_knot&oldid=1" || !strings.Contains(text, "License: Creative Commons") {
		t.Errorf("get_summary = %v\n%s", out, text)
	}

	out, _ = e.call(s, "get_sections", map[string]any{"collection": collection, "path": "Test_knot"})
	if fmt.Sprint(out["sections"]) != "[map[id:Tying level:2 title:Tying] map[id:Variants level:3 title:Variants] map[id:See_also level:2 title:See also]]" {
		t.Errorf("get_sections = %v", out["sections"])
	}

	// Paging: the pieces add up to the whole article, and each carries attribution.
	var whole strings.Builder
	offset, calls := 0, 0
	for {
		out, text = e.call(s, "get_article", map[string]any{"collection": collection, "path": "Test_knot", "max_chars": 1000, "offset": offset})
		whole.WriteString(out["markdown"].(string))
		next, _ := out["next_offset"].(float64)
		if calls++; next == 0 {
			break
		}
		if !strings.Contains(text, fmt.Sprintf("call get_article with offset %d", int(next))) || !strings.Contains(text, "License: ") {
			t.Fatalf("page text lacks the continuation or attribution:\n%s", text)
		}
		offset = int(next)
	}
	total := int(out["total_chars"].(float64))
	if calls < 4 || len([]rune(whole.String())) != total || !strings.HasPrefix(whole.String(), "# Test knot") ||
		!strings.HasSuffix(whole.String(), "License: Creative Commons Attribution-Share Alike 4.0 <https://creativecommons.org/licenses/by-sa/4.0/deed.en>\n") {
		t.Errorf("%d pages, %d of %d characters", calls, len([]rune(whole.String())), total)
	}

	out, _ = e.call(s, "get_article", map[string]any{"collection": collection, "path": "Test_knot", "section": "Tying"})
	if md := out["markdown"].(string); !strings.Contains(md, "## Tying") || strings.Contains(md, "See also") {
		t.Errorf("section = %s", md)
	}

	out, _ = e.call(s, "random_article", nil)
	if out["path"] != "Test_knot" || out["title"] != "Test knot" {
		t.Errorf("random_article = %v", out)
	}

	// Errors are tool results the model can read, not protocol errors.
	if _, text := e.call(s, "get_summary", map[string]any{"collection": "nope", "path": "X"}); !strings.Contains(text, `unknown collection "nope"`) {
		t.Errorf("unknown collection = %q", text)
	}
	if _, text := e.call(s, "get_article", map[string]any{"collection": collection, "path": "Missing"}); !strings.Contains(text, "no article") {
		t.Errorf("missing article = %q", text)
	}
	if _, text := e.call(s, "search", map[string]any{"limit": 5}); !strings.Contains(text, "query") {
		t.Errorf("missing query = %q", text)
	}
}

func TestResource(t *testing.T) {
	e := newEnv(t, 0)
	s := e.client()
	tpl, err := s.ListResourceTemplates(t.Context(), nil)
	if err != nil || len(tpl.ResourceTemplates) != 1 || tpl.ResourceTemplates[0].URITemplate != "lorehouse://{collection}/{+path}" {
		t.Fatalf("templates = %+v, %v", tpl, err)
	}
	res, err := s.ReadResource(t.Context(), &sdk.ReadResourceParams{URI: "lorehouse://" + collection + "/Test_knot"})
	if err != nil {
		t.Fatal(err)
	}
	if c := res.Contents[0]; c.MIMEType != "text/markdown" || !strings.HasPrefix(c.Text, "# Test knot") || !strings.Contains(c.Text, "License:") {
		t.Errorf("resource = %+v", c)
	}
	if _, err := s.ReadResource(t.Context(), &sdk.ReadResourceParams{URI: "lorehouse://" + collection + "/Missing"}); err == nil {
		t.Error("read a missing article")
	}
}

func TestStateless(t *testing.T) {
	e := newEnv(t, 0)
	// A tools/call with no initialize works, and no session is issued.
	resp := e.post("192.0.2.1", listCollections)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Mcp-Session-Id") != "" ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || !strings.Contains(resp.Body, dated) {
		t.Errorf("tools/call = %d %v %s", resp.StatusCode, resp.Header, resp.Body)
	}
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		req, _ := http.NewRequestWithContext(t.Context(), m, e.srv.URL, nil)
		req.Header.Set("Accept", "application/json, text/event-stream")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d", m, r.StatusCode)
		}
	}
}

func TestOriginAndSwitch(t *testing.T) {
	e := newEnv(t, 0)
	for origin, want := range map[string]int{"https://evil.example": 403, "null": 403, public: 200, "": 200} {
		hdr := []string{}
		if origin != "" {
			hdr = []string{"Origin", origin}
		}
		if r := e.post("192.0.2.1", listCollections, hdr...); r.StatusCode != want {
			t.Errorf("Origin %q = %d, want %d", origin, r.StatusCode, want)
		}
	}
	e.setMCP(settings.MCP{Enabled: false, RatePerMin: 60, ConcurrencyPerIP: 4})
	if r := e.post("192.0.2.1", listCollections); r.StatusCode != http.StatusNotFound {
		t.Errorf("disabled = %d", r.StatusCode)
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t, 0)
	e.setMCP(settings.MCP{Enabled: true, RatePerMin: 6, ConcurrencyPerIP: 4}) // burst 5
	for i := range 5 {
		if r := e.post("192.0.2.1", listCollections); r.StatusCode != http.StatusOK {
			t.Fatalf("request %d = %d", i, r.StatusCode)
		}
	}
	r := e.post("192.0.2.1", listCollections)
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" {
		t.Errorf("6th = %d %q", r.StatusCode, r.Header.Get("Retry-After"))
	}
	if r := e.post("192.0.2.2", listCollections); r.StatusCode != http.StatusOK {
		t.Errorf("another IP = %d", r.StatusCode)
	}
	// A new rate applies at once.
	e.setMCP(settings.MCP{Enabled: true, RatePerMin: 6000, ConcurrencyPerIP: 4})
	if r := e.post("192.0.2.1", listCollections); r.StatusCode != http.StatusOK {
		t.Errorf("after raising the rate = %d", r.StatusCode)
	}
}

const slowSearch = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"x"}}}`

// inFlight starts n slow searches from ip and waits until kiwix-serve has them.
func (e *env) inFlight(ip string, n int, wg *sync.WaitGroup) {
	e.t.Helper()
	before := e.searches.Load()
	for range n {
		wg.Go(func() {
			req, _ := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.srv.URL, strings.NewReader(slowSearch))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("X-Forwarded-For", ip)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		})
	}
	deadline := time.Now().Add(5 * time.Second)
	for e.searches.Load()-before < int32(n) {
		if time.Now().After(deadline) {
			e.t.Fatal("slow searches didn't start")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConcurrencyCaps(t *testing.T) {
	t.Run("per IP", func(t *testing.T) {
		e := newEnv(t, 0)
		e.setMCP(settings.MCP{Enabled: true, RatePerMin: 6000, ConcurrencyPerIP: 2})
		e.hold = make(chan struct{})
		var wg sync.WaitGroup
		e.inFlight("192.0.2.1", 2, &wg)
		r := e.post("192.0.2.1", listCollections)
		if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") != "1" {
			t.Errorf("third from the same IP = %d %q", r.StatusCode, r.Header.Get("Retry-After"))
		}
		// One IP's slow calls don't block another IP.
		if r := e.post("192.0.2.2", listCollections); r.StatusCode != http.StatusOK {
			t.Errorf("another IP = %d", r.StatusCode)
		}
		close(e.hold)
		wg.Wait()
		if r := e.post("192.0.2.1", listCollections); r.StatusCode != http.StatusOK {
			t.Errorf("after the slow calls finished = %d", r.StatusCode)
		}
	})
	t.Run("global", func(t *testing.T) {
		e := newEnv(t, 2)
		e.hold = make(chan struct{})
		var wg sync.WaitGroup
		e.inFlight("192.0.2.1", 1, &wg)
		e.inFlight("192.0.2.2", 1, &wg)
		if r := e.post("192.0.2.3", listCollections); r.StatusCode != http.StatusTooManyRequests {
			t.Errorf("over the global cap = %d", r.StatusCode)
		}
		close(e.hold)
		wg.Wait()
	})
}
