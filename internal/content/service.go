// SPDX-License-Identifier: MIT

// Package content is Lorehouse's public, read-only content API: collections, title
// suggestions, full-text search, cleaned articles and random pages. The HTTP
// handlers, the UI and the MCP server all go through Service.
package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/titleindex"
)

// Indexes finds a collection's open title index.
type Indexes interface {
	Get(urlName string) *titleindex.Index
}

// Kiwix is what the content API asks kiwix-serve. *kiwix.Client implements it.
type Kiwix interface {
	Raw(ctx context.Context, dated, entry string) ([]byte, string, error)
	Search(ctx context.Context, q string, collections []string, start, count int) (kiwix.SearchResult, error)
	Suggest(ctx context.Context, dated, term string, count int) ([]kiwix.Suggestion, error)
	Random(ctx context.Context, dated string) (string, error)
	MainPage(ctx context.Context, dated string) (string, error)
}

type Config struct {
	PublicURL   *url.URL
	Kiwix       Kiwix
	Ready       func() bool
	Catalog     func() *kiwix.Catalog
	Indexes     Indexes
	SearchLimit int // the most collections one full-text search may cover (kiwix-serve -s)
	CacheBytes  int // processed-article cache; default 64 MiB
	// MaxProcessing caps articles fetched and cleaned at once; default
	// GOMAXPROCS (at least 2). An article can be 32 MiB of HTML, parsed
	// into a DOM several times that size, so this bounds memory too.
	MaxProcessing int
	Log           *slog.Logger
}

type Service struct {
	cfg   Config
	kiwix Kiwix
	cache *lru
	work  chan struct{}
}

func New(cfg Config) *Service {
	if cfg.CacheBytes == 0 {
		cfg.CacheBytes = 64 << 20
	}
	if cfg.SearchLimit == 0 {
		cfg.SearchLimit = 4
	}
	if cfg.MaxProcessing == 0 {
		cfg.MaxProcessing = max(2, runtime.GOMAXPROCS(0))
	}
	return &Service{
		cfg:   cfg,
		kiwix: cfg.Kiwix,
		cache: newLRU(cfg.CacheBytes),
		work:  make(chan struct{}, cfg.MaxProcessing),
	}
}

// Error is a client error with its HTTP status. Callers outside HTTP (MCP)
// match it to tell a missing article from a failure.
type Error = httpjson.Error

var errUnavailable = &Error{Status: http.StatusServiceUnavailable, Msg: "the content server is starting; try again in a few seconds"}

// resolved is a collection as a client named it, and the version it resolved to.
type resolved struct {
	name       string // what the client asked for: an alias or a dated name
	dated      string
	collection kiwix.Collection
}

func (s *Service) resolve(name string) (resolved, error) {
	cat := s.cfg.Catalog()
	dated, _, ok := cat.Resolve(name)
	if !ok {
		return resolved{}, httpjson.Errorf(http.StatusNotFound, "unknown collection %q", name)
	}
	b, _ := cat.Collection(dated)
	return resolved{name: name, dated: dated, collection: b}, nil
}

// collections resolves the named collections, or every current collection when names is empty.
func (s *Service) collections(names []string) ([]resolved, error) {
	var out []resolved
	if len(names) == 0 {
		for _, nb := range s.cfg.Catalog().Current() {
			out = append(out, resolved{name: nb.Name, dated: nb.Collection.URLName(), collection: nb.Collection})
		}
		return out, nil
	}
	for _, n := range names {
		r, err := s.resolve(n)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// CollectionInfo describes one installed ZIM.
type CollectionInfo struct {
	ID           string   `json:"id"`
	Collection   string   `json:"collection"` // dated URL name, e.g. wikipedia_en_all_maxi_2026-08
	Alias        string   `json:"alias"`      // undated name; empty if this isn't the newest version
	Name         string   `json:"name"`       // ZIM Name metadata, shared by every version
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	Language     string   `json:"language"`
	Flavour      string   `json:"flavour,omitempty"`
	Date         string   `json:"date"`
	Creator      string   `json:"creator,omitempty"`
	Publisher    string   `json:"publisher,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	ArticleCount int64    `json:"article_count"`
	MediaCount   int64    `json:"media_count"`
	SizeBytes    int64    `json:"size_bytes"`
	Latest       bool     `json:"latest"`
	TitleIndex   bool     `json:"title_index"` // typo-tolerant suggestions are ready
}

// Collections lists every installed version, newest first within each pack.
func (s *Service) Collections() []CollectionInfo {
	cat := s.cfg.Catalog()
	var out []CollectionInfo
	for _, b := range cat.Collections() {
		n := b.URLName()
		alias := cat.Alias(n)
		_, _, dated := kiwix.SplitDated(n)
		info := CollectionInfo{
			ID: b.ID, Collection: n, Alias: alias, Name: b.Name, Title: b.Title, Description: b.Description,
			Language: b.Language, Flavour: b.Flavour, Date: b.Date, Creator: b.Creator, Publisher: b.Publisher,
			ArticleCount: b.ArticleCount, MediaCount: b.MediaCount, SizeBytes: b.SizeKB * 1024,
			Latest: alias != "" || !dated, TitleIndex: s.cfg.Indexes != nil && s.cfg.Indexes.Get(n) != nil,
		}
		for _, t := range strings.Split(b.Tags, ";") {
			if t != "" && !strings.HasPrefix(t, "_") {
				info.Tags = append(info.Tags, t)
			}
		}
		out = append(out, info)
	}
	slices.SortStableFunc(out, func(a, b CollectionInfo) int {
		ka, kb := packKey(a.Collection), packKey(b.Collection)
		if c := strings.Compare(ka, kb); c != 0 {
			return c
		}
		return strings.Compare(b.Collection, a.Collection)
	})
	return out
}

func packKey(n string) string {
	if alias, _, ok := kiwix.SplitDated(n); ok {
		return alias
	}
	return n
}

// Suggestion is a title match in one collection.
type Suggestion struct {
	Collection   string `json:"collection"`
	Title        string `json:"title"`
	Path         string `json:"path"`
	RedirectFrom string `json:"redirect_from,omitempty"`
	URL          string `json:"url"`
	rank         uint32
	fuzzy        bool
}

const maxSuggest = 20

// Suggest returns titles starting with q (allowing typos for longer queries)
// across collections, or every current collection. Collections without a title index use
// kiwix-serve's own suggestions.
func (s *Service) Suggest(ctx context.Context, q string, collections []string, limit int) ([]Suggestion, error) {
	limit = min(max(limit, 1), maxSuggest)
	if strings.TrimSpace(q) == "" {
		return nil, httpjson.Errorf(http.StatusBadRequest, "q is required")
	}
	rs, err := s.collections(collections)
	if err != nil {
		return nil, err
	}
	var all []Suggestion
	var failed error
	answered := 0
	for _, r := range rs {
		if x := s.index(r.dated); x != nil {
			got, err := x.Suggest(q, limit)
			if err == nil {
				for _, g := range got {
					all = append(all, Suggestion{Collection: r.name, Title: g.Title, Path: g.Path, RedirectFrom: g.RedirectFrom,
						URL: WikiURL(r.name, g.Path), rank: g.Rank, fuzzy: g.Fuzzy})
				}
				answered++
				continue
			}
			if !errors.Is(err, titleindex.ErrClosed) {
				return nil, err
			}
		}
		// A collection without an index falls back to kiwix-serve. If that fails,
		// skip the collection rather than lose the other collections' suggestions.
		if !s.cfg.Ready() {
			failed = errUnavailable
			continue
		}
		got, err := s.kiwix.Suggest(ctx, r.dated, q, limit)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.cfg.Log.Warn("kiwix-serve suggestions failed; skipping the collection", "collection", r.dated, "err", err)
			failed = err
			continue
		}
		answered++
		for _, g := range got {
			all = append(all, Suggestion{Collection: r.name, Title: g.Value, Path: g.Path, URL: WikiURL(r.name, g.Path)})
		}
	}
	if answered == 0 && failed != nil {
		return nil, failed
	}
	// Across collections: exact prefix matches before typo matches, then by rank.
	slices.SortStableFunc(all, func(a, b Suggestion) int {
		if a.fuzzy != b.fuzzy {
			if b.fuzzy {
				return -1
			}
			return 1
		}
		return int(b.rank) - int(a.rank)
	})
	return all[:min(len(all), limit)], nil
}

func (s *Service) index(dated string) *titleindex.Index {
	if s.cfg.Indexes == nil {
		return nil
	}
	return s.cfg.Indexes.Get(dated)
}

// SearchResults is one page of full-text search results.
type SearchResults struct {
	Query   string      `json:"query"`
	Total   int64       `json:"total"`
	Start   int         `json:"start"`
	Count   int         `json:"count"`
	Results []SearchHit `json:"results"`
}

type SearchHit struct {
	Collection string `json:"collection"`
	Title      string `json:"title"`
	Path       string `json:"path"`
	Snippet    string `json:"snippet"`
	WordCount  int64  `json:"word_count"`
	URL        string `json:"url"`
}

const maxSearchCount = 50

// Search runs a full-text search. kiwix-serve searches several collections only
// when they share a language, so without collections it picks the current collections
// in lang, which is then required if they differ.
func (s *Service) Search(ctx context.Context, q string, collections []string, lang string, start, count int) (SearchResults, error) {
	if strings.TrimSpace(q) == "" {
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "q is required")
	}
	count = min(max(count, 1), maxSearchCount)
	start = max(start, 0)
	rs, err := s.collections(collections)
	if err != nil {
		return SearchResults{}, err
	}
	if lang != "" {
		rs = slices.DeleteFunc(rs, func(r resolved) bool { return r.collection.Language != lang })
	}
	if len(rs) == 0 {
		return SearchResults{}, httpjson.Errorf(http.StatusNotFound, "no collections to search")
	}
	langs := map[string]bool{}
	for _, r := range rs {
		langs[r.collection.Language] = true
	}
	if len(langs) > 1 {
		var ls []string
		for l := range langs {
			ls = append(ls, l)
		}
		slices.Sort(ls)
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "these collections are in different languages (%s); pick one with lang or collection", strings.Join(ls, ", "))
	}
	if len(rs) > s.cfg.SearchLimit {
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "one search can cover at most %d collections; pick some with collection", s.cfg.SearchLimit)
	}
	if !s.cfg.Ready() {
		return SearchResults{}, errUnavailable
	}
	names := map[string]string{} // dated -> the name the client used
	var dated []string
	for _, r := range rs {
		names[r.dated] = r.name
		dated = append(dated, r.dated)
	}
	res, err := s.kiwix.Search(ctx, q, dated, start, count)
	if _, ok := errors.AsType[kiwix.UpstreamError](err); ok {
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "search failed; the collection may have no full-text index")
	}
	if err != nil {
		return SearchResults{}, err
	}
	out := SearchResults{Query: q, Total: res.Total, Start: start, Count: len(res.Items), Results: []SearchHit{}}
	for _, it := range res.Items {
		name := names[it.Dated]
		if name == "" {
			name = it.Dated
		}
		out.Results = append(out.Results, SearchHit{Collection: name, Title: it.Title, Path: it.Path, Snippet: snippetPolicy.Sanitize(it.Snippet),
			WordCount: it.WordCount, URL: WikiURL(name, it.Path)})
	}
	return out, nil
}

// ArticleResult is a cleaned article and where it came from.
type ArticleResult struct {
	Collection     string `json:"collection"`
	Version        string `json:"version"`
	Path           string `json:"path"`
	RedirectedFrom string `json:"redirected_from,omitempty"`
	URL            string `json:"url"`
	*Article
}

type cached struct {
	article        *Article
	path           string
	redirectedFrom string
}

// Article fetches, cleans and caches an article. Redirects are followed.
// An empty path is the collection's main page.
func (s *Service) Article(ctx context.Context, collection, path string) (ArticleResult, error) {
	r, err := s.articleTarget(collection, path)
	if err != nil {
		return ArticleResult{}, err
	}
	key := r.name + "\x00" + r.dated + "\x00" + path
	c, ok := s.cache.get(key)
	if !ok {
		if !s.cfg.Ready() {
			return ArticleResult{}, errUnavailable
		}
		select {
		case s.work <- struct{}{}:
			defer func() { <-s.work }()
		case <-ctx.Done():
			return ArticleResult{}, ctx.Err()
		}
		// Another request for the same article may have filled the cache while this one waited.
		c, ok = s.cache.get(key)
	}
	if !ok {
		entry := path
		if entry == "" {
			entry, err = s.kiwix.MainPage(ctx, r.dated)
			switch {
			case errors.Is(err, kiwix.ErrNotFound):
				return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "%s has no main page", r.name)
			case err != nil:
				return ArticleResult{}, err
			}
		}
		raw, final, err := s.kiwix.Raw(ctx, r.dated, entry)
		switch {
		case errors.Is(err, kiwix.ErrNotFound):
			return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "no article %q in %s", entry, r.name)
		case errors.Is(err, kiwix.ErrNotHTML):
			return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "%q in %s is not an article", entry, r.name)
		case err != nil:
			return ArticleResult{}, err
		}
		a, err := process(raw, links{collection: r.name, dated: r.dated, path: final})
		if errors.Is(err, errNotHTML) {
			return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "%q in %s is not an article", entry, r.name)
		}
		if err != nil {
			return ArticleResult{}, err
		}
		c = &cached{article: a, path: final}
		if path != "" && final != path {
			c.redirectedFrom = path
		}
		s.cache.add(key, c, a.size()+len(key))
	}
	return ArticleResult{Collection: r.name, Version: r.dated, Path: c.path, RedirectedFrom: c.redirectedFrom,
		URL: WikiURL(r.name, c.path), Article: c.article}, nil
}

// articleTarget resolves an article's collection and checks its path (empty for
// the main page). "." and ".." segments are rejected: they would step outside
// the collection on kiwix-serve.
func (s *Service) articleTarget(collection, path string) (resolved, error) {
	r, err := s.resolve(collection)
	if err != nil {
		return resolved{}, err
	}
	if path == "" {
		return r, nil
	}
	for seg := range strings.SplitSeq(path, "/") {
		if seg == "." || seg == ".." {
			return resolved{}, httpjson.Errorf(http.StatusBadRequest, "invalid article path")
		}
	}
	return r, nil
}

// Section returns the HTML of one section of an article.
func (a ArticleResult) Section(id string) (string, bool) { return section(a.HTML, id) }

// Markdown converts the article, or one section of it, to Markdown with
// absolute links, ending with its source and license.
func (s *Service) Markdown(a ArticleResult, sectionID string) (string, error) {
	body := a.HTML
	if sectionID != "" {
		var ok bool
		if body, ok = a.Section(sectionID); !ok {
			return "", httpjson.Errorf(http.StatusNotFound, "no section %q", sectionID)
		}
	}
	md, err := markdown(body, strings.TrimSuffix(s.cfg.PublicURL.String(), "/"))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# " + a.Title + "\n\n" + md + "\n")
	if a.SourceURL != "" || a.License != nil {
		b.WriteString("\n---\n\n")
		if a.SourceURL != "" {
			b.WriteString("Source: <" + a.SourceURL + ">\n")
		}
		if a.License != nil {
			b.WriteString("License: " + a.License.Name)
			if a.License.URL != "" {
				b.WriteString(" <" + a.License.URL + ">")
			}
			b.WriteString("\n")
		}
	}
	return b.String(), nil
}

// RandomResult is a random article.
type RandomResult struct {
	Collection string `json:"collection"`
	Title      string `json:"title"`
	Path       string `json:"path"`
	URL        string `json:"url"`
}

// Random picks a random article from a collection, or from a current collection chosen
// in proportion to its article count.
func (s *Service) Random(ctx context.Context, collection string) (RandomResult, error) {
	var names []string
	if collection != "" {
		names = []string{collection}
	}
	rs, err := s.collections(names)
	if err != nil {
		return RandomResult{}, err
	}
	if len(rs) == 0 {
		return RandomResult{}, httpjson.Errorf(http.StatusNotFound, "no collections installed")
	}
	r := rs[0]
	if len(rs) > 1 {
		var total int64
		for _, x := range rs {
			total += max(x.collection.ArticleCount, 1)
		}
		n := rand.Int64N(total)
		for _, x := range rs {
			if n -= max(x.collection.ArticleCount, 1); n < 0 {
				r = x
				break
			}
		}
	}
	if !s.cfg.Ready() {
		return RandomResult{}, errUnavailable
	}
	p, err := s.kiwix.Random(ctx, r.dated)
	if err != nil {
		return RandomResult{}, err
	}
	title := strings.ReplaceAll(p, "_", " ")
	if x := s.index(r.dated); x != nil {
		if t, ok := x.Title(p); ok {
			title = t
		}
	}
	return RandomResult{Collection: r.name, Title: title, Path: p, URL: WikiURL(r.name, p)}, nil
}

// etag identifies one rendering of a cached article.
func etag(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(append(parts, renderVersion), "\x00")))
	return `"` + hex.EncodeToString(h[:12]) + `"`
}

// renderVersion changes whenever article processing changes its output.
// 2: a mobile-format page's title heading is no longer repeated in the body.
// 3: toc is [] rather than null for a page without headings.
const renderVersion = "3"
