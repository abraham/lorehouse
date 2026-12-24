// SPDX-License-Identifier: MIT

// Package content is Lorehouse's public, read-only content API: packs, title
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

// Indexes finds a pack's open title index.
type Indexes interface {
	Get(urlName string) *titleindex.Index
}

// Kiwix is what the content API asks kiwix-serve. *kiwix.Client implements it.
type Kiwix interface {
	Raw(ctx context.Context, version, entry string) ([]byte, string, error)
	Search(ctx context.Context, q string, versions []string, start, count int) (kiwix.SearchResult, error)
	Suggest(ctx context.Context, version, term string, count int) ([]kiwix.Suggestion, error)
	Random(ctx context.Context, version string) (string, error)
	MainPage(ctx context.Context, version string) (string, error)
}

type Config struct {
	PublicURL   *url.URL
	Kiwix       Kiwix
	Ready       func() bool
	Catalog     func() *kiwix.Catalog
	Indexes     Indexes
	SearchLimit int // the most packs one full-text search may cover (kiwix-serve -s)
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

func (s *Service) resolve(name string) (kiwix.Pack, error) {
	p, ok := s.cfg.Catalog().Resolve(name)
	if !ok {
		return kiwix.Pack{}, httpjson.Errorf(http.StatusNotFound, "unknown pack %q", name)
	}
	return p, nil
}

// packs resolves the named packs, or every pack when names is empty.
func (s *Service) packs(names []string) ([]kiwix.Pack, error) {
	if len(names) == 0 {
		return slices.Clone(s.cfg.Catalog().Packs()), nil
	}
	var out []kiwix.Pack
	for _, n := range names {
		p, err := s.resolve(n)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// PackInfo describes an installed pack by its primary edition.
type PackInfo struct {
	Pack         string   `json:"pack"`    // undated, e.g. wikipedia_en_all_maxi
	Version      string   `json:"version"` // the primary edition, e.g. wikipedia_en_all_maxi_2026-08
	ID           string   `json:"id"`      // the primary edition's UUID
	Name         string   `json:"name"`    // ZIM Name metadata, without the flavour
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
	TitleIndex   bool     `json:"title_index"` // typo-tolerant suggestions are ready
}

// Packs lists the installed packs, sorted by name.
func (s *Service) Packs() []PackInfo {
	out := []PackInfo{}
	for _, p := range s.cfg.Catalog().Packs() {
		z := p.Primary
		info := PackInfo{
			Pack: p.Name, Version: z.URLName(), ID: z.ID, Name: z.Name, Title: z.Title, Description: z.Description,
			Language: z.Language, Flavour: z.Flavour, Date: z.Date, Creator: z.Creator, Publisher: z.Publisher,
			ArticleCount: z.ArticleCount, MediaCount: z.MediaCount, SizeBytes: z.SizeKB * 1024,
			TitleIndex: s.index(z.URLName()) != nil,
		}
		for _, t := range strings.Split(z.Tags, ";") {
			if t != "" && !strings.HasPrefix(t, "_") {
				info.Tags = append(info.Tags, t)
			}
		}
		out = append(out, info)
	}
	return out
}

// Suggestion is a title match in one pack.
type Suggestion struct {
	Pack         string `json:"pack"`
	Title        string `json:"title"`
	Path         string `json:"path"`
	RedirectFrom string `json:"redirect_from,omitempty"`
	URL          string `json:"url"`
	rank         uint32
	fuzzy        bool
}

const maxSuggest = 20

// Suggest returns titles starting with q (allowing typos for longer queries)
// in the named packs, or in every pack. Packs without a title index use
// kiwix-serve's own suggestions.
func (s *Service) Suggest(ctx context.Context, q string, packs []string, limit int) ([]Suggestion, error) {
	limit = min(max(limit, 1), maxSuggest)
	if strings.TrimSpace(q) == "" {
		return nil, httpjson.Errorf(http.StatusBadRequest, "q is required")
	}
	ps, err := s.packs(packs)
	if err != nil {
		return nil, err
	}
	var all []Suggestion
	var failed error
	answered := 0
	for _, p := range ps {
		version := p.Primary.URLName()
		if x := s.index(version); x != nil {
			got, err := x.Suggest(q, limit)
			if err == nil {
				for _, g := range got {
					all = append(all, Suggestion{Pack: p.Name, Title: g.Title, Path: g.Path, RedirectFrom: g.RedirectFrom,
						URL: WikiURL(p.Name, g.Path), rank: g.Rank, fuzzy: g.Fuzzy})
				}
				answered++
				continue
			}
			if !errors.Is(err, titleindex.ErrClosed) {
				return nil, err
			}
		}
		// A pack without an index falls back to kiwix-serve. If that fails,
		// skip the pack rather than lose the other packs' suggestions.
		if !s.cfg.Ready() {
			failed = errUnavailable
			continue
		}
		got, err := s.kiwix.Suggest(ctx, version, q, limit)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			s.cfg.Log.Warn("kiwix-serve suggestions failed; skipping the pack", "version", version, "err", err)
			failed = err
			continue
		}
		answered++
		for _, g := range got {
			all = append(all, Suggestion{Pack: p.Name, Title: g.Value, Path: g.Path, URL: WikiURL(p.Name, g.Path)})
		}
	}
	if answered == 0 && failed != nil {
		return nil, failed
	}
	// Across packs: exact prefix matches before typo matches, then by rank.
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

func (s *Service) index(version string) *titleindex.Index {
	if s.cfg.Indexes == nil {
		return nil
	}
	return s.cfg.Indexes.Get(version)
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
	Pack      string `json:"pack"`
	Title     string `json:"title"`
	Path      string `json:"path"`
	Snippet   string `json:"snippet"`
	WordCount int64  `json:"word_count"`
	URL       string `json:"url"`
}

const maxSearchCount = 50

// Search runs a full-text search. kiwix-serve searches several packs only
// when they share a language, so without packs it searches every pack in
// lang, which is then required if they differ.
func (s *Service) Search(ctx context.Context, q string, packs []string, lang string, start, count int) (SearchResults, error) {
	if strings.TrimSpace(q) == "" {
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "q is required")
	}
	count = min(max(count, 1), maxSearchCount)
	start = max(start, 0)
	ps, err := s.packs(packs)
	if err != nil {
		return SearchResults{}, err
	}
	if lang != "" {
		ps = slices.DeleteFunc(ps, func(p kiwix.Pack) bool { return p.Primary.Language != lang })
	}
	if len(ps) == 0 {
		return SearchResults{}, httpjson.Errorf(http.StatusNotFound, "no packs to search")
	}
	langs := map[string]bool{}
	for _, p := range ps {
		langs[p.Primary.Language] = true
	}
	if len(langs) > 1 {
		var ls []string
		for l := range langs {
			ls = append(ls, l)
		}
		slices.Sort(ls)
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "these packs are in different languages (%s); pick one with lang or pack", strings.Join(ls, ", "))
	}
	if len(ps) > s.cfg.SearchLimit {
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "one search can cover at most %d packs; pick some with pack", s.cfg.SearchLimit)
	}
	if !s.cfg.Ready() {
		return SearchResults{}, errUnavailable
	}
	var versions []string
	for _, p := range ps {
		versions = append(versions, p.Primary.URLName())
	}
	res, err := s.kiwix.Search(ctx, q, versions, start, count)
	if _, ok := errors.AsType[kiwix.UpstreamError](err); ok {
		return SearchResults{}, httpjson.Errorf(http.StatusBadRequest, "search failed; the pack may have no full-text index")
	}
	if err != nil {
		return SearchResults{}, err
	}
	out := SearchResults{Query: q, Total: res.Total, Start: start, Count: len(res.Items), Results: []SearchHit{}}
	for _, it := range res.Items {
		name := kiwix.PackName(it.Version)
		out.Results = append(out.Results, SearchHit{Pack: name, Title: it.Title, Path: it.Path, Snippet: snippetPolicy.Sanitize(it.Snippet),
			WordCount: it.WordCount, URL: WikiURL(name, it.Path)})
	}
	return out, nil
}

// ArticleResult is a cleaned article and where it came from.
type ArticleResult struct {
	Pack           string `json:"pack"`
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
// An empty path is the pack's main page.
func (s *Service) Article(ctx context.Context, pack, path string) (ArticleResult, error) {
	p, err := s.articleTarget(pack, path)
	if err != nil {
		return ArticleResult{}, err
	}
	version := p.Primary.URLName()
	key := version + "\x00" + path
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
			entry, err = s.kiwix.MainPage(ctx, version)
			switch {
			case errors.Is(err, kiwix.ErrNotFound):
				return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "%s has no main page", p.Name)
			case err != nil:
				return ArticleResult{}, err
			}
		}
		raw, final, err := s.kiwix.Raw(ctx, version, entry)
		switch {
		case errors.Is(err, kiwix.ErrNotFound):
			return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "no article %q in %s", entry, p.Name)
		case errors.Is(err, kiwix.ErrNotHTML):
			return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "%q in %s is not an article", entry, p.Name)
		case err != nil:
			return ArticleResult{}, err
		}
		a, err := process(raw, links{pack: p.Name, version: version, path: final})
		if errors.Is(err, errNotHTML) {
			return ArticleResult{}, httpjson.Errorf(http.StatusNotFound, "%q in %s is not an article", entry, p.Name)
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
	return ArticleResult{Pack: p.Name, Version: version, Path: c.path, RedirectedFrom: c.redirectedFrom,
		URL: WikiURL(p.Name, c.path), Article: c.article}, nil
}

// articleTarget resolves an article's pack and checks its path (empty for
// the main page). "." and ".." segments are rejected: they would step outside
// the pack on kiwix-serve.
func (s *Service) articleTarget(pack, path string) (kiwix.Pack, error) {
	p, err := s.resolve(pack)
	if err != nil {
		return kiwix.Pack{}, err
	}
	if path == "" {
		return p, nil
	}
	for seg := range strings.SplitSeq(path, "/") {
		if seg == "." || seg == ".." {
			return kiwix.Pack{}, httpjson.Errorf(http.StatusBadRequest, "invalid article path")
		}
	}
	return p, nil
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
	Pack  string `json:"pack"`
	Title string `json:"title"`
	Path  string `json:"path"`
	URL   string `json:"url"`
}

// Random picks a random article from a pack, or from one chosen
// in proportion to its article count.
func (s *Service) Random(ctx context.Context, pack string) (RandomResult, error) {
	var names []string
	if pack != "" {
		names = []string{pack}
	}
	ps, err := s.packs(names)
	if err != nil {
		return RandomResult{}, err
	}
	if len(ps) == 0 {
		return RandomResult{}, httpjson.Errorf(http.StatusNotFound, "no packs installed")
	}
	picked := ps[0]
	if len(ps) > 1 {
		var total int64
		for _, p := range ps {
			total += max(p.Primary.ArticleCount, 1)
		}
		n := rand.Int64N(total)
		for _, p := range ps {
			if n -= max(p.Primary.ArticleCount, 1); n < 0 {
				picked = p
				break
			}
		}
	}
	if !s.cfg.Ready() {
		return RandomResult{}, errUnavailable
	}
	path, err := s.kiwix.Random(ctx, picked.Primary.URLName())
	if err != nil {
		return RandomResult{}, err
	}
	title := strings.ReplaceAll(path, "_", " ")
	if x := s.index(picked.Primary.URLName()); x != nil {
		if t, ok := x.Title(path); ok {
			title = t
		}
	}
	return RandomResult{Pack: picked.Name, Title: title, Path: path, URL: WikiURL(picked.Name, path)}, nil
}

// etag identifies one rendering of a cached article.
func etag(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(append(parts, renderVersion), "\x00")))
	return `"` + hex.EncodeToString(h[:12]) + `"`
}

// renderVersion changes whenever article processing changes its output.
// 2: a mobile-format page's title heading is no longer repeated in the body.
// 3: toc is [] rather than null for a page without headings.
// 4: names the pack, not the collection.
const renderVersion = "4"
