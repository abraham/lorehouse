// SPDX-License-Identifier: MIT

package content

import (
	"bytes"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Article is a ZIM page cleaned for the reader, the API and MCP.
type Article struct {
	Title       string    `json:"title"`
	Lead        string    `json:"lead"`
	TOC         []Heading `json:"toc"`
	HTML        string    `json:"-"` // sanitized body, links rewritten
	SourceURL   string    `json:"source_url,omitempty"`
	License     *License  `json:"license,omitempty"`
	Attribution string    `json:"attribution,omitempty"`
}

type Heading struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Level int    `json:"level"`
}

type License struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

func (a *Article) size() int {
	n := len(a.Title) + len(a.Lead) + len(a.HTML) + len(a.SourceURL) + len(a.Attribution) + 256
	for _, h := range a.TOC {
		n += len(h.ID) + len(h.Title) + 32
	}
	return n
}

// links says where rewritten links and images point.
type links struct {
	collection string // the name the client asked for: articles link within it
	dated      string // the resolved version: images are immutable within it
	path       string // the article's path, which relative links resolve against
}

// removeClasses are MediaWiki and mwoffliner chrome with no place in a
// cleaned article.
var removeClasses = []string{
	"mw-empty-elt", "navbox", "navbox-styles", "catlinks", "mw-editsection", "noprint", "metadata",
	"ambox", "sistersitebox", "side-box", "mw-jump-link", "hatnote", "mw-authority-control", "zim-footer",
}

var removeTags = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Link: true, atom.Meta: true, atom.Noscript: true, atom.Template: true,
	atom.Iframe: true, atom.Object: true, atom.Embed: true, atom.Form: true, atom.Input: true, atom.Button: true,
	atom.Nav: true,
}

var errNotHTML = errors.New("not an HTML article")

// process cleans a raw ZIM page.
func process(raw []byte, l links) (*Article, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	a := &Article{}
	if h := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.H1 && attr(n, "id") == "firstHeading" }); h != nil {
		a.Title = text(h)
	} else if t := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Title }); t != nil {
		a.Title = text(t)
	}
	if footer := find(doc, hasClass("zim-footer")); footer != nil {
		footerInfo(a, footer)
	}

	mediaWiki := true
	root := find(doc, hasClass("mw-parser-output"))
	if root == nil {
		mediaWiki = false
		for _, tag := range []atom.Atom{atom.Main, atom.Article, atom.Body} {
			if root = find(doc, func(n *html.Node) bool { return n.DataAtom == tag }); root != nil {
				break
			}
		}
	}
	if root == nil {
		return nil, errNotHTML
	}
	clean(root, l)
	// The title shows above the article. Generic pages repeat it as their first
	// heading, and so do mwoffliner's mobile (Minerva) ZIMs, as a section-0 <h1>
	// inside the content; on MediaWiki pages only a heading that is the title goes.
	if h := find(root, func(n *html.Node) bool { return n.DataAtom == atom.H1 }); h != nil {
		heading := strings.Join(strings.Fields(text(h)), " ")
		if !mediaWiki || heading == strings.Join(strings.Fields(a.Title), " ") {
			if a.Title == "" {
				a.Title = heading
			}
			h.Parent.RemoveChild(h)
		}
	}
	a.Lead = lead(root)
	a.TOC = toc(root)

	var buf bytes.Buffer
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if err := html.Render(&buf, c); err != nil {
			return nil, err
		}
	}
	a.HTML = policy.Sanitize(buf.String())
	return a, nil
}

// footerInfo reads mwoffliner's footer: "This page is issued from <a>Wikipedia</a>.
// The text is available under <a>Creative Commons …</a>."
func footerInfo(a *Article, footer *html.Node) {
	a.Attribution = strings.Join(strings.Fields(text(footer)), " ")
	walk(footer, func(n *html.Node) bool {
		if n.DataAtom != atom.A {
			return true
		}
		href := attr(n, "href")
		switch {
		case licenseURL(href):
			if a.License == nil {
				a.License = &License{Name: text(n), URL: href}
			}
		case strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://"):
			if a.SourceURL == "" {
				a.SourceURL = href
			}
		}
		return true
	})
}

// licenseURL reports whether href is an http(s) link to a Creative Commons
// or GNU license. The href is ZIM content and goes out unsanitized in the
// API and MCP, so a substring match would let javascript: URLs through.
func licenseURL(href string) bool {
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	switch host := strings.ToLower(u.Hostname()); host {
	case "creativecommons.org", "www.creativecommons.org":
		return true
	case "gnu.org", "www.gnu.org":
		return strings.HasPrefix(u.Path, "/licenses")
	}
	return false
}

// clean removes chrome and rewrites links and media in place.
func clean(root *html.Node, l links) {
	var doomed []*html.Node
	walk(root, func(n *html.Node) bool {
		if n.Type == html.CommentNode {
			doomed = append(doomed, n)
			return false
		}
		if n.Type != html.ElementNode {
			return true
		}
		if removeTags[n.DataAtom] || attr(n, "role") == "navigation" {
			doomed = append(doomed, n)
			return false
		}
		for _, c := range removeClasses {
			if hasClass(c)(n) {
				doomed = append(doomed, n)
				return false
			}
		}
		switch n.DataAtom {
		case atom.A:
			if href, ok := attrOK(n, "href"); ok {
				setAttr(n, "href", l.article(href))
			}
		case atom.Img, atom.Source:
			if src, ok := attrOK(n, "src"); ok {
				setAttr(n, "src", l.media(src))
			}
			delAttr(n, "srcset")
		}
		return true
	})
	for _, n := range doomed {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
	}
}

// resolve turns a link relative to the article into a ZIM path and fragment;
// ok is false for external, absolute and fragment-only links.
func (l links) resolve(ref string) (path, frag string, ok bool) {
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "" || u.Host != "" || strings.HasPrefix(ref, "/") || u.Path == "" {
		return "", "", false
	}
	base := &url.URL{Path: "/" + l.path}
	r := base.ResolveReference(&url.URL{Path: u.Path})
	return strings.TrimPrefix(r.Path, "/"), u.Fragment, true
}

func (l links) article(ref string) string {
	p, frag, ok := l.resolve(ref)
	if !ok {
		return ref
	}
	out := WikiURL(l.collection, p)
	if frag != "" {
		out += "#" + url.PathEscape(frag)
	}
	return out
}

func (l links) media(ref string) string {
	p, _, ok := l.resolve(ref)
	if !ok {
		return ref
	}
	return kiwix.RawPath(l.dated, p)
}

// snippetPolicy keeps only kiwix-serve's <b> highlights in search snippets:
// they're ZIM text, and the UI renders them as HTML on Lorehouse's origin.
var snippetPolicy = bluemonday.NewPolicy().AllowElements("b")

// WikiURL is the reader URL of an article.
func WikiURL(collection, path string) string {
	return "/wiki/" + url.PathEscape(collection) + "/" + escapePath(path)
}

// escapePath escapes each segment of a ZIM path, keeping the slashes.
func escapePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// lead is the text of the paragraphs before the first heading.
func lead(root *html.Node) string {
	start := root
	if s := find(root, func(n *html.Node) bool {
		return n.DataAtom == atom.Section && attr(n, "data-mw-section-id") == "0"
	}); s != nil {
		start = s
	}
	var paras []string
	for c := start.FirstChild; c != nil; c = c.NextSibling {
		if isHeading(c) || (c.DataAtom == atom.Section && len(paras) > 0) {
			break
		}
		if c.DataAtom == atom.P {
			if t := strings.Join(strings.Fields(text(c)), " "); t != "" {
				paras = append(paras, t)
			}
		}
	}
	return strings.Join(paras, "\n\n")
}

var slugUnsafe = regexp.MustCompile(`[^\p{L}\p{N}_-]+`)

// toc lists the headings below the title, giving ids to those without one.
func toc(root *html.Node) []Heading {
	out := []Heading{} // [] in JSON, not null, for a page without headings
	used := map[string]bool{}
	walk(root, func(n *html.Node) bool {
		if !isHeading(n) || n.DataAtom == atom.H1 {
			return true
		}
		title := strings.Join(strings.Fields(text(n)), " ")
		if title == "" {
			return false
		}
		id := attr(n, "id")
		if id == "" {
			base := strings.Trim(slugUnsafe.ReplaceAllString(title, "_"), "_")
			if base == "" {
				base = "section"
			}
			id = base
			for i := 2; used[id]; i++ {
				id = base + "_" + strconv.Itoa(i)
			}
			setAttr(n, "id", id)
		}
		used[id] = true
		out = append(out, Heading{ID: id, Title: title, Level: int(n.Data[1] - '0')})
		return false
	})
	return out
}

// section returns the HTML of one section: the heading with the id and what
// follows it up to the next heading of the same or a higher level.
func section(body, id string) (string, bool) {
	root, err := fragment(body)
	if err != nil {
		return "", false
	}
	h := find(root, func(n *html.Node) bool { return isHeading(n) && attr(n, "id") == id })
	if h == nil {
		return "", false
	}
	level := headingLevel(h)
	if hasClass("mw-heading")(h.Parent) {
		h = h.Parent // MediaWiki wraps headings: <div class="mw-heading"><h2>
	}
	var buf bytes.Buffer
	if p := h.Parent; p.DataAtom == atom.Section && firstElement(p) == h {
		_ = html.Render(&buf, p) // Parsoid sections nest their subsections
		return buf.String(), true
	}
	for n := h; n != nil; n = n.NextSibling {
		if l := headingLevel(n); n != h && l > 0 && l <= level {
			break
		}
		_ = html.Render(&buf, n)
	}
	return buf.String(), true
}

// headingLevel is 1–6 for a heading or a MediaWiki heading wrapper, else 0.
func headingLevel(n *html.Node) int {
	if hasClass("mw-heading")(n) {
		if c := firstElement(n); c != nil {
			n = c
		}
	}
	if !isHeading(n) {
		return 0
	}
	return int(n.Data[1] - '0')
}

func fragment(body string) (*html.Node, error) {
	root := &html.Node{Type: html.ElementNode, DataAtom: atom.Body, Data: "body"}
	nodes, err := html.ParseFragment(strings.NewReader(body), root)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	return root, nil
}

var markdownConverter = converter.NewConverter(converter.WithPlugins(
	base.NewBasePlugin(), commonmark.NewCommonmarkPlugin(),
	table.NewTablePlugin(table.WithCellPaddingBehavior(table.CellPaddingBehaviorMinimal), table.WithSkipEmptyRows(true)),
))

// markdown converts sanitized HTML for tools and language models: images and
// citation markers are dropped, and links are made absolute with publicURL.
func markdown(body, publicURL string) (string, error) {
	root, err := fragment(body)
	if err != nil {
		return "", err
	}
	var doomed []*html.Node
	walk(root, func(n *html.Node) bool {
		if n.DataAtom == atom.Img || (n.DataAtom == atom.Sup && (hasClass("reference")(n) || hasClass("mw-ref")(n))) {
			doomed = append(doomed, n)
			return false
		}
		return true
	})
	for _, n := range doomed {
		n.Parent.RemoveChild(n)
	}
	md, err := markdownConverter.ConvertNode(root, converter.WithDomain(publicURL))
	return strings.TrimSpace(string(md)), err
}

var policy = func() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	p.AllowElements("section", "figure", "figcaption", "details", "summary")
	p.AllowAttrs("id").Matching(regexp.MustCompile(`^[\p{L}\p{N}_.:-]+$`)).Globally()
	p.AllowAttrs("class").Matching(regexp.MustCompile(`^[a-zA-Z0-9 _-]+$`)).Globally()
	p.AllowAttrs("loading", "decoding").OnElements("img")
	p.RequireNoFollowOnLinks(false) // internal links stay plain; external ones get nofollow below
	p.RequireNoFollowOnFullyQualifiedLinks(true)
	p.RequireNoReferrerOnFullyQualifiedLinks(true)
	return p
}()

func walk(n *html.Node, fn func(*html.Node) bool) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		if fn(c) {
			walk(c, fn)
		}
		c = next
	}
}

func find(n *html.Node, match func(*html.Node) bool) *html.Node {
	var found *html.Node
	walk(n, func(c *html.Node) bool {
		if found != nil {
			return false
		}
		if c.Type == html.ElementNode && match(c) {
			found = c
			return false
		}
		return true
	})
	return found
}

func firstElement(n *html.Node) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			return c
		}
	}
	return nil
}

func isHeading(n *html.Node) bool {
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		return true
	}
	return false
}

// text is the node's visible text, without citation markers.
func text(n *html.Node) string {
	var b strings.Builder
	var rec func(*html.Node)
	rec = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case n.DataAtom == atom.Style || n.DataAtom == atom.Script:
		case n.DataAtom == atom.Sup && (hasClass("reference")(n) || hasClass("mw-ref")(n)):
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				rec(c)
			}
		}
	}
	rec(n)
	return strings.TrimSpace(b.String())
}

func hasClass(class string) func(*html.Node) bool {
	return func(n *html.Node) bool {
		for _, c := range strings.Fields(attr(n, "class")) {
			if c == class {
				return true
			}
		}
		return false
	}
}

func attr(n *html.Node, key string) string {
	v, _ := attrOK(n, key)
	return v
}

func attrOK(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func setAttr(n *html.Node, key, val string) {
	for i, a := range n.Attr {
		if a.Namespace == "" && a.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

func delAttr(n *html.Node, key string) {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Namespace != "" || a.Key != key {
			out = append(out, a)
		}
	}
	n.Attr = out
}
