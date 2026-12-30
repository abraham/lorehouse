// SPDX-License-Identifier: MIT

package kiwix

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// Client speaks kiwix-serve's HTTP API on its loopback address: raw
// entries, full-text search, suggestions, random articles and the catalog.
// Everything Lorehouse asks kiwix-serve, other than through the browser
// proxy, goes through it, so kiwix-serve's routes and formats are known in
// this package only.
type Client struct {
	base string // http://127.0.0.1:8081/kiwix
	http *http.Client
}

// NewClient returns a client for kiwix-serve at addr (host:port). A nil hc
// uses one that never follows redirects (Raw and Random read them), times
// out after 30 s, and keeps loopback connections open for reuse.
func NewClient(addr string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{
			Timeout:       30 * time.Second,
			Transport:     &http.Transport{MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Client{base: "http://" + addr + Root, http: hc}
}

const (
	maxArticleBytes = 32 << 20
	maxRedirects    = 5
)

var (
	// ErrNotFound is a missing entry.
	ErrNotFound = errors.New("kiwix: no such entry")
	// ErrNotHTML is an entry that isn't an HTML page, such as an image.
	ErrNotHTML = errors.New("kiwix: entry is not HTML")
)

// UpstreamError is a client error (4xx) from kiwix-serve, such as a search
// it refuses; callers pass it on as a bad request.
type UpstreamError struct{ Status int }

func (e UpstreamError) Error() string { return fmt.Sprintf("kiwix-serve answered %d", e.Status) }

// RawPath is the path of an entry's raw content:
// /kiwix/raw/<version>/content/<path>. The browser proxy serves the same path
// on Lorehouse's origin, so it works there too.
func RawPath(version, entry string) string {
	return Root + "/raw/" + url.PathEscape(version) + "/content/" + escapeSegments(entry)
}

func escapeSegments(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func (c *Client) get(ctx context.Context, p string, q url.Values) (*http.Response, error) {
	u := c.base + p
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	return c.http.Do(req)
}

// Raw fetches an HTML entry, following redirect entries, and returns its
// body and the path it ended at.
func (c *Client) Raw(ctx context.Context, version, entry string) ([]byte, string, error) {
	for range maxRedirects {
		resp, err := c.get(ctx, strings.TrimPrefix(RawPath(version, entry), Root), nil)
		if err != nil {
			return nil, "", err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxArticleBytes+1))
		_ = resp.Body.Close()
		if err != nil {
			return nil, "", err
		}
		switch {
		case resp.StatusCode == http.StatusOK:
			if len(body) > maxArticleBytes {
				return nil, "", errors.New("kiwix: entry too large")
			}
			if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "text/html" {
				return nil, "", ErrNotHTML
			}
			return body, entry, nil
		case resp.StatusCode == http.StatusNotFound:
			return nil, "", ErrNotFound
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			next, ok := contentPath(resp.Header.Get("Location"), version)
			if !ok {
				return nil, "", fmt.Errorf("kiwix: unexpected redirect to %q", resp.Header.Get("Location"))
			}
			entry = next
		default:
			return nil, "", fmt.Errorf("kiwix-serve answered %d for %s", resp.StatusCode, entry)
		}
	}
	return nil, "", errors.New("kiwix: too many redirects")
}

// contentPath extracts the entry path from "/kiwix/content/<version>/<path>".
func contentPath(location, version string) (string, bool) {
	u, err := url.Parse(location)
	if err != nil {
		return "", false
	}
	p, ok := strings.CutPrefix(u.Path, Root+"/content/"+version+"/")
	return p, ok && p != ""
}

// SearchResult is one page of full-text search results.
type SearchResult struct {
	Total int64
	Items []SearchItem
}

// SearchItem is one result. Snippet is kiwix-serve's HTML, with <b> around
// the matches; it's ZIM text, so sanitize it before showing it.
type SearchItem struct {
	Title     string
	Version   string
	Path      string
	Snippet   string
	WordCount int64
}

type rss struct {
	Channel struct {
		Total int64 `xml:"http://a9.com/-/spec/opensearch/1.1/ totalResults"`
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			WordCount   string `xml:"wordCount"`
		} `xml:"item"`
	} `xml:"channel"`
}

// Search runs a full-text search over versions (their URL names).
func (c *Client) Search(ctx context.Context, q string, versions []string, start, count int) (SearchResult, error) {
	v := url.Values{"pattern": {q}, "format": {"xml"}, "start": {strconv.Itoa(start)}, "pageLength": {strconv.Itoa(count)}}
	v["books.name"] = versions
	resp, err := c.get(ctx, "/search", v)
	if err != nil {
		return SearchResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode < 500 {
			return SearchResult{}, UpstreamError{resp.StatusCode}
		}
		return SearchResult{}, fmt.Errorf("kiwix-serve search answered %d", resp.StatusCode)
	}
	var doc rss
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&doc); err != nil {
		return SearchResult{}, fmt.Errorf("parsing kiwix search results: %w", err)
	}
	out := SearchResult{Total: doc.Channel.Total}
	for _, it := range doc.Channel.Items {
		u, err := url.Parse(it.Link)
		if err != nil {
			continue
		}
		rest, ok := strings.CutPrefix(u.Path, Root+"/content/")
		version, p, ok2 := strings.Cut(rest, "/")
		if !ok || !ok2 {
			continue
		}
		wc, _ := strconv.ParseInt(strings.NewReplacer(",", "", ".", "", " ", "").Replace(it.WordCount), 10, 64)
		out.Items = append(out.Items, SearchItem{Title: it.Title, Version: version, Path: p, Snippet: strings.TrimSpace(it.Description), WordCount: wc})
	}
	return out, nil
}

// Suggestion is a title kiwix-serve suggests.
type Suggestion struct {
	Value string `json:"value"`
	Kind  string `json:"kind"`
	Path  string `json:"path"`
}

// Suggest is kiwix-serve's own title suggestion, for versions without a title
// index. Its "containing …" full-text shortcuts are dropped, and the
// HTML-escaped strings it sends are unescaped.
func (c *Client) Suggest(ctx context.Context, version, term string, count int) ([]Suggestion, error) {
	resp, err := c.get(ctx, "/suggest", url.Values{"content": {version}, "term": {term}, "count": {strconv.Itoa(count)}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kiwix-serve suggest answered %d", resp.StatusCode)
	}
	var items []Suggestion
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&items); err != nil {
		return nil, err
	}
	out := items[:0]
	for _, it := range items {
		if it.Kind != "path" || it.Path == "" {
			continue
		}
		it.Value, it.Path = html.UnescapeString(it.Value), html.UnescapeString(it.Path)
		out = append(out, it)
	}
	return out, nil
}

// Random returns the path of a random article in a version.
func (c *Client) Random(ctx context.Context, version string) (string, error) {
	resp, err := c.get(ctx, "/random", url.Values{"content": {version}})
	if err != nil {
		return "", err
	}
	_ = resp.Body.Close()
	if p, ok := contentPath(resp.Header.Get("Location"), version); ok && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return p, nil
	}
	return "", fmt.Errorf("kiwix-serve random answered %d", resp.StatusCode)
}

// MainPage returns the path of a version's main page: kiwix-serve redirects the
// version's own URL to it, with the namespace old ZIMs need (A/Main_Page).
func (c *Client) MainPage(ctx context.Context, version string) (string, error) {
	resp, err := c.get(ctx, "/content/"+url.PathEscape(version), nil)
	if err != nil {
		return "", err
	}
	_ = resp.Body.Close()
	switch p, ok := contentPath(resp.Header.Get("Location"), version); {
	case ok && resp.StatusCode >= 300 && resp.StatusCode < 400:
		return p, nil
	case resp.StatusCode == http.StatusNotFound:
		return "", ErrNotFound
	}
	return "", fmt.Errorf("kiwix-serve answered %d for the main page of %s", resp.StatusCode, version)
}

// Up reports whether kiwix-serve answers its catalog root.
func (c *Client) Up(ctx context.Context) bool {
	resp, err := c.get(ctx, "/catalog/v2/root.xml", nil)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// HasZIM reports whether kiwix-serve's catalog lists the version with this URL
// name, i.e. whether a reload has taken effect.
func (c *Client) HasZIM(ctx context.Context, urlName string) (bool, error) {
	resp, err := c.get(ctx, "/catalog/v2/entries", url.Values{"count": {"-1"}})
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("kiwix catalog: %s", resp.Status)
	}
	var feed struct {
		Entries []struct {
			Links []struct {
				Type string `xml:"type,attr"`
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.NewDecoder(resp.Body).Decode(&feed); err != nil {
		return false, err
	}
	for _, e := range feed.Entries {
		for _, l := range e.Links {
			if name, err := url.PathUnescape(path.Base(l.Href)); err == nil && l.Type == "text/html" && name == urlName {
				return true, nil
			}
		}
	}
	return false, nil
}
