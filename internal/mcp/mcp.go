// SPDX-License-Identifier: MIT

// Package mcp serves the Model Context Protocol at /mcp: anonymous,
// read-only tools and a resource template over the content API. It's
// stateless (no Mcp-Session-Id, plain JSON answers), so it keeps nothing per
// client. Per-IP rate and concurrency limits, a global in-flight cap, an
// Origin check and an on/off switch come from the runtime settings.
package mcp

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/abraham/lorehouse/internal/content"
	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/ratelimit"
	"github.com/abraham/lorehouse/internal/realip"
	"github.com/abraham/lorehouse/internal/settings"
)

// Metrics receives MCP measurements; nil disables them.
type Metrics interface {
	MCPToolCall(tool string, ok bool)
	MCPRejected(reason string)
}

type Config struct {
	Content     *content.Service
	PublicURL   *url.URL
	Settings    func() settings.MCP
	MaxInflight int // in-flight requests from all clients; default 32
	Version     string
	Log         *slog.Logger
	Metrics     Metrics
}

type Handler struct {
	cfg    Config
	origin string
	stream http.Handler

	mu       sync.Mutex
	rate     int // the rate the limiter was built for
	limiter  *ratelimit.IP
	perIP    map[netip.Addr]int
	inflight int
}

func New(cfg Config) *Handler {
	if cfg.MaxInflight == 0 {
		cfg.MaxInflight = 32
	}
	h := &Handler{cfg: cfg, origin: origin(cfg.PublicURL), perIP: map[netip.Addr]int{}}
	server := sdk.NewServer(&sdk.Implementation{Name: "lorehouse", Title: "Lorehouse", Version: cfg.Version}, &sdk.ServerOptions{
		Instructions: "Lorehouse serves offline copies of Wikipedia and other Kiwix packs. Use suggest_titles to find an " +
			"article by name, search for full text, then get_summary, get_sections or get_article to read it. Collections are " +
			"named like wikipedia_en_all_maxi (the newest version) or with a date suffix for one version; list_collections shows " +
			"them. Cite the url, source_url and license that every article result carries.",
	})
	h.register(server)
	h.stream = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// Lorehouse sits behind a proxy that may reach it over loopback with the
		// public Host header; the Origin check below covers DNS rebinding.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        256 << 10,
	})
	return h
}

func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s := h.cfg.Settings()
	if !s.Enabled {
		h.reject(w, "disabled", http.StatusNotFound, "MCP is turned off on this server", 0)
		return
	}
	// Browsers send Origin; only Lorehouse's own pages may call /mcp from one.
	// A DNS-rebinding page has its own origin (or "null"), so it's refused.
	if o := r.Header.Get("Origin"); o != "" && o != h.origin {
		h.reject(w, "origin", http.StatusForbidden, "cross-origin requests are not allowed", 0)
		return
	}
	ip := ratelimit.Key(realip.FromContext(r.Context()))
	if ok, wait := h.limiterFor(s.RatePerMin).Allow(ip); !ok {
		h.reject(w, "rate", http.StatusTooManyRequests, "too many requests", int(math.Ceil(wait.Seconds())))
		return
	}
	if !h.acquire(ip, s.ConcurrencyPerIP) {
		h.reject(w, "concurrency", http.StatusTooManyRequests, "too many requests in progress", 1)
		return
	}
	defer h.release(ip)
	h.stream.ServeHTTP(w, r)
}

// limiterFor returns the per-IP limiter, rebuilt when the rate setting changes.
func (h *Handler) limiterFor(perMinute int) *ratelimit.IP {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.limiter == nil || h.rate != perMinute {
		h.limiter = ratelimit.NewIP(perMinute, max(5, perMinute/6), 100_000)
		h.rate = perMinute
	}
	return h.limiter
}

func (h *Handler) acquire(ip netip.Addr, perIP int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inflight >= h.cfg.MaxInflight || h.perIP[ip] >= perIP {
		return false
	}
	h.inflight++
	h.perIP[ip]++
	return true
}

func (h *Handler) release(ip netip.Addr) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.inflight--
	if h.perIP[ip]--; h.perIP[ip] <= 0 {
		delete(h.perIP, ip)
	}
}

func (h *Handler) reject(w http.ResponseWriter, reason string, code int, msg string, retryAfter int) {
	if h.cfg.Metrics != nil {
		h.cfg.Metrics.MCPRejected(reason)
	}
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	httpjson.WriteError(w, code, msg)
}

// Tools.

var (
	closedWorld = false
	readOnly    = &sdk.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld}
)

const (
	maxSearch       = 20
	maxSuggest      = 20
	defaultMaxChars = 8000
	maxMaxChars     = 50_000
	maxResource     = 200_000 // characters of Markdown in a resource read
)

type CollectionOut struct {
	Collection   string `json:"collection" jsonschema:"the name to use in other tools: the undated alias for the newest version"`
	Version      string `json:"version" jsonschema:"the dated name of this version"`
	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
	Language     string `json:"language" jsonschema:"ISO 639-3 code"`
	Date         string `json:"date"`
	ArticleCount int64  `json:"article_count"`
	Latest       bool   `json:"latest" jsonschema:"whether this is the newest version of its pack"`
}

type ListCollectionsOut struct {
	Collections []CollectionOut `json:"collections"`
}

type SearchIn struct {
	Query      string `json:"query" jsonschema:"words to find in article text"`
	Collection string `json:"collection,omitempty" jsonschema:"a collection from list_collections; default: the largest installed"`
	Limit      int    `json:"limit,omitempty" jsonschema:"results to return, 1 to 20; default 10"`
}

type SearchHit struct {
	Title      string `json:"title"`
	Collection string `json:"collection"`
	Path       string `json:"path"`
	Snippet    string `json:"snippet"`
	WordCount  int64  `json:"word_count"`
	URL        string `json:"url"`
}

type SearchOut struct {
	Collection string      `json:"collection"`
	Total      int64       `json:"total"`
	Results    []SearchHit `json:"results"`
}

type SuggestIn struct {
	Prefix     string `json:"prefix" jsonschema:"the start of a title; typos are tolerated from 4 characters"`
	Collection string `json:"collection,omitempty" jsonschema:"a collection from list_collections; default: every newest version"`
	Limit      int    `json:"limit,omitempty" jsonschema:"titles to return, 1 to 20; default 10"`
}

type Title struct {
	Title        string `json:"title"`
	Collection   string `json:"collection"`
	Path         string `json:"path"`
	RedirectFrom string `json:"redirect_from,omitempty" jsonschema:"the alternative title that matched"`
	URL          string `json:"url"`
}

type SuggestOut struct {
	Results []Title `json:"results"`
}

type ArticleIn struct {
	Collection string `json:"collection" jsonschema:"a collection from list_collections"`
	Path       string `json:"path" jsonschema:"the article's path, as returned by search or suggest_titles"`
}

// Source is what every article result carries for attribution.
type Source struct {
	URL         string `json:"url" jsonschema:"the article in Lorehouse"`
	SourceURL   string `json:"source_url,omitempty" jsonschema:"the original page"`
	License     string `json:"license,omitempty"`
	LicenseURL  string `json:"license_url,omitempty"`
	Attribution string `json:"attribution,omitempty"`
}

type SummaryOut struct {
	Title      string `json:"title"`
	Collection string `json:"collection"`
	Path       string `json:"path"`
	Summary    string `json:"summary"`
	Source
}

type Section struct {
	ID    string `json:"id" jsonschema:"pass as section to get_article"`
	Title string `json:"title"`
	Level int    `json:"level"`
}

type SectionsOut struct {
	Title      string    `json:"title"`
	Collection string    `json:"collection"`
	Path       string    `json:"path"`
	Sections   []Section `json:"sections"`
	Source
}

type GetArticleIn struct {
	Collection string `json:"collection" jsonschema:"a collection from list_collections"`
	Path       string `json:"path" jsonschema:"the article's path"`
	Section    string `json:"section,omitempty" jsonschema:"a section id from get_sections: only that section"`
	MaxChars   int    `json:"max_chars,omitempty" jsonschema:"characters to return, 500 to 50000; default 8000"`
	Offset     int    `json:"offset,omitempty" jsonschema:"where to continue, from next_offset of the previous call"`
}

type GetArticleOut struct {
	Title      string `json:"title"`
	Collection string `json:"collection"`
	Path       string `json:"path"`
	Markdown   string `json:"markdown"`
	Offset     int    `json:"offset"`
	NextOffset int    `json:"next_offset,omitempty" jsonschema:"set when there's more: pass it as offset"`
	TotalChars int    `json:"total_chars"`
	Source
}

type RandomIn struct {
	Collection string `json:"collection,omitempty" jsonschema:"a collection from list_collections; default: any newest version"`
}

func (h *Handler) register(s *sdk.Server) {
	addTool(h, s, "list_collections", "List collections", "Lists the installed collections (Wikipedia and other Kiwix packs) and their versions.",
		func(ctx context.Context, _ struct{}) (*sdk.CallToolResult, ListCollectionsOut, error) {
			out := ListCollectionsOut{Collections: []CollectionOut{}}
			for _, b := range h.cfg.Content.Collections() {
				name := b.Collection
				if b.Alias != "" {
					name = b.Alias
				}
				out.Collections = append(out.Collections, CollectionOut{Collection: name, Version: b.Collection, Title: b.Title, Description: b.Description,
					Language: b.Language, Date: b.Date, ArticleCount: b.ArticleCount, Latest: b.Latest})
			}
			return nil, out, nil
		})

	addTool(h, s, "search", "Search articles", "Full-text search in one collection, with snippets. Returns paths for get_article.",
		func(ctx context.Context, in SearchIn) (*sdk.CallToolResult, SearchOut, error) {
			collection := in.Collection
			if collection == "" {
				collection = h.largestCollection()
			}
			res, err := h.cfg.Content.Search(ctx, in.Query, []string{collection}, "", 0, clamp(in.Limit, 10, maxSearch))
			if err != nil {
				return nil, SearchOut{}, toolError(err)
			}
			out := SearchOut{Collection: collection, Total: res.Total, Results: []SearchHit{}}
			for _, r := range res.Results {
				out.Results = append(out.Results, SearchHit{Title: r.Title, Collection: r.Collection, Path: r.Path, Snippet: plain(r.Snippet),
					WordCount: r.WordCount, URL: h.abs(r.URL)})
			}
			return nil, out, nil
		})

	addTool(h, s, "suggest_titles", "Find titles", "Finds articles whose title starts with a prefix, tolerating typos. Fast; try it before search when you know the name.",
		func(ctx context.Context, in SuggestIn) (*sdk.CallToolResult, SuggestOut, error) {
			var collections []string
			if in.Collection != "" {
				collections = []string{in.Collection}
			}
			res, err := h.cfg.Content.Suggest(ctx, in.Prefix, collections, clamp(in.Limit, 10, maxSuggest))
			if err != nil {
				return nil, SuggestOut{}, toolError(err)
			}
			out := SuggestOut{Results: []Title{}}
			for _, r := range res {
				out.Results = append(out.Results, Title{Title: r.Title, Collection: r.Collection, Path: r.Path, RedirectFrom: r.RedirectFrom, URL: h.abs(r.URL)})
			}
			return nil, out, nil
		})

	addTool(h, s, "get_summary", "Get a summary", "Returns an article's introduction as plain text. Cheap; use it before get_article.",
		func(ctx context.Context, in ArticleIn) (*sdk.CallToolResult, SummaryOut, error) {
			a, err := h.cfg.Content.Article(ctx, in.Collection, in.Path)
			if err != nil {
				return nil, SummaryOut{}, toolError(err)
			}
			out := SummaryOut{Title: a.Title, Collection: a.Collection, Path: a.Path, Summary: a.Lead, Source: h.source(a)}
			text := "# " + a.Title + "\n\n" + a.Lead + "\n\n" + attribution(out.Source)
			return textResult(text), out, nil
		})

	addTool(h, s, "get_sections", "List sections", "Returns an article's table of contents; pass a section id to get_article to read just that part.",
		func(ctx context.Context, in ArticleIn) (*sdk.CallToolResult, SectionsOut, error) {
			a, err := h.cfg.Content.Article(ctx, in.Collection, in.Path)
			if err != nil {
				return nil, SectionsOut{}, toolError(err)
			}
			out := SectionsOut{Title: a.Title, Collection: a.Collection, Path: a.Path, Sections: []Section{}, Source: h.source(a)}
			for _, t := range a.TOC {
				out.Sections = append(out.Sections, Section{ID: t.ID, Title: t.Title, Level: t.Level})
			}
			return nil, out, nil
		})

	addTool(h, s, "get_article", "Read an article", "Returns an article (or one section) as Markdown, max_chars at a time; continue with next_offset.",
		func(ctx context.Context, in GetArticleIn) (*sdk.CallToolResult, GetArticleOut, error) {
			a, err := h.cfg.Content.Article(ctx, in.Collection, in.Path)
			if err != nil {
				return nil, GetArticleOut{}, toolError(err)
			}
			md, err := h.cfg.Content.Markdown(a, in.Section)
			if err != nil {
				return nil, GetArticleOut{}, toolError(err)
			}
			chunk, next, total := page(md, max(in.Offset, 0), clamp(in.MaxChars, defaultMaxChars, maxMaxChars, 500))
			out := GetArticleOut{Title: a.Title, Collection: a.Collection, Path: a.Path, Markdown: chunk, Offset: max(in.Offset, 0),
				NextOffset: next, TotalChars: total, Source: h.source(a)}
			text := chunk
			if next > 0 {
				text += "\n\n[" + strconv.Itoa(total-next) + " more characters: call get_article with offset " + strconv.Itoa(next) + "]\n\n" +
					attribution(out.Source)
			}
			return textResult(text), out, nil
		})

	addTool(h, s, "random_article", "Random article", "Picks a random article.",
		func(ctx context.Context, in RandomIn) (*sdk.CallToolResult, Title, error) {
			r, err := h.cfg.Content.Random(ctx, in.Collection)
			if err != nil {
				return nil, Title{}, toolError(err)
			}
			return nil, Title{Title: r.Title, Collection: r.Collection, Path: r.Path, URL: h.abs(r.URL)}, nil
		})

	s.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "lorehouse://{collection}/{+path}",
		Name:        "article",
		Title:       "Article",
		Description: "An article as Markdown, e.g. lorehouse://wikipedia_en_all_maxi/Bowline",
		MIMEType:    "text/markdown",
	}, h.readResource)
}

// addTool registers a read-only tool and counts its calls.
func addTool[In, Out any](h *Handler, s *sdk.Server, name, title, desc string, fn func(context.Context, In) (*sdk.CallToolResult, Out, error)) {
	sdk.AddTool(s, &sdk.Tool{Name: name, Title: title, Description: desc, Annotations: readOnly},
		func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, Out, error) {
			res, out, err := fn(ctx, in)
			if h.cfg.Metrics != nil {
				h.cfg.Metrics.MCPToolCall(name, err == nil)
			}
			if err != nil && !errors.As(err, new(*content.Error)) && ctx.Err() == nil {
				h.cfg.Log.Warn("MCP tool failed", "tool", name, "err", err)
			}
			return res, out, err
		})
}

var resourceURI = regexp.MustCompile(`^lorehouse://([^/]+)/(.+)$`)

func (h *Handler) readResource(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
	uri := req.Params.URI
	m := resourceURI.FindStringSubmatch(uri)
	if m == nil {
		return nil, sdk.ResourceNotFoundError(uri)
	}
	collection, err1 := url.PathUnescape(m[1])
	path, err2 := url.PathUnescape(m[2])
	if err1 != nil || err2 != nil {
		return nil, sdk.ResourceNotFoundError(uri)
	}
	a, err := h.cfg.Content.Article(ctx, collection, path)
	if ce := (*content.Error)(nil); errors.As(err, &ce) && ce.Status == http.StatusNotFound {
		return nil, sdk.ResourceNotFoundError(uri)
	}
	if err != nil {
		return nil, toolError(err)
	}
	md, err := h.cfg.Content.Markdown(a, "")
	if err != nil {
		return nil, err
	}
	if chunk, next, _ := page(md, 0, maxResource); next > 0 {
		md = chunk + "\n\n[Truncated. Use the get_article tool with offset " + strconv.Itoa(next) + " for the rest.]\n\n" + attribution(h.source(a))
	}
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: "text/markdown", Text: md}}}, nil
}

// toolError turns content errors into messages a model can act on; others
// are reported without internals.
func toolError(err error) error {
	var ce *content.Error
	if errors.As(err, &ce) {
		return errors.New(ce.Msg)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errors.New("the content server failed; try again")
}

func (h *Handler) largestCollection() string {
	var best content.CollectionInfo
	for _, b := range h.cfg.Content.Collections() {
		if b.Latest && b.ArticleCount >= best.ArticleCount {
			best = b
		}
	}
	if best.Alias != "" {
		return best.Alias
	}
	return best.Collection
}

func (h *Handler) abs(path string) string {
	return strings.TrimSuffix(h.cfg.PublicURL.String(), "/") + path
}

func (h *Handler) source(a content.ArticleResult) Source {
	s := Source{URL: h.abs(a.URL), SourceURL: a.SourceURL, Attribution: a.Attribution}
	if a.License != nil {
		s.License, s.LicenseURL = a.License.Name, a.License.URL
	}
	return s
}

func attribution(s Source) string {
	parts := []string{"Read in Lorehouse: " + s.URL}
	if s.SourceURL != "" {
		parts = append(parts, "Source: "+s.SourceURL)
	}
	if s.License != "" {
		parts = append(parts, "License: "+s.License)
	}
	return strings.Join(parts, "\n")
}

func textResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

// page returns up to n characters (runes) of s from offset, the offset to
// continue from (0 when done), and the total length in characters.
func page(s string, offset, n int) (string, int, int) {
	total := utf8.RuneCountInString(s)
	if offset >= total {
		return "", 0, total
	}
	runes := []rune(s)
	end := min(offset+n, total)
	next := 0
	if end < total {
		next = end
	}
	return string(runes[offset:end]), next, total
}

// clamp returns v, or def when unset, kept within [lo, hi] (lo defaults to 1).
func clamp(v, def, hi int, lo ...int) int {
	low := 1
	if len(lo) > 0 {
		low = lo[0]
	}
	if v == 0 {
		v = def
	}
	return min(max(v, low), hi)
}

var tags = regexp.MustCompile(`<[^>]*>`)

// plain turns a search snippet's HTML (<b> highlights only) into text.
func plain(s string) string {
	return html.UnescapeString(tags.ReplaceAllString(s, ""))
}
