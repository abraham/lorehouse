// SPDX-License-Identifier: MIT

package content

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
	"strconv"
	"strings"

	"github.com/microcosm-cc/bluemonday"
)

// kiwixClient calls kiwix-serve's endpoints on its loopback address.
type kiwixClient struct {
	base   string // http://127.0.0.1:8081/kiwix
	client *http.Client
}

const (
	maxArticleBytes = 32 << 20
	maxRedirects    = 5
)

var errNotFound = errors.New("not found")

// upstreamError is a kiwix-serve status Lorehouse passes on as a bad request.
type upstreamError struct{ status int }

func (e upstreamError) Error() string { return fmt.Sprintf("kiwix-serve answered %d", e.status) }

func (k *kiwixClient) get(ctx context.Context, path string, q url.Values) (*http.Response, error) {
	u := k.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	return k.client.Do(req)
}

// raw fetches an article's HTML, following redirect entries. It returns the
// final path.
func (k *kiwixClient) raw(ctx context.Context, dated, path string) ([]byte, string, error) {
	for range maxRedirects {
		resp, err := k.get(ctx, "/raw/"+url.PathEscape(dated)+"/content/"+escapePath(path), nil)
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
				return nil, "", errors.New("article too large")
			}
			if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "text/html" {
				return nil, "", errNotHTML
			}
			return body, path, nil
		case resp.StatusCode == http.StatusNotFound:
			return nil, "", errNotFound
		case resp.StatusCode >= 300 && resp.StatusCode < 400:
			next, ok := contentPath(resp.Header.Get("Location"), dated)
			if !ok {
				return nil, "", fmt.Errorf("unexpected redirect to %q", resp.Header.Get("Location"))
			}
			path = next
		default:
			return nil, "", fmt.Errorf("kiwix-serve answered %d for %s", resp.StatusCode, path)
		}
	}
	return nil, "", errors.New("too many redirects")
}

// contentPath extracts the ZIM path from "/kiwix/content/<dated>/<path>".
func contentPath(location, dated string) (string, bool) {
	u, err := url.Parse(location)
	if err != nil {
		return "", false
	}
	p, ok := strings.CutPrefix(u.Path, "/kiwix/content/"+dated+"/")
	return p, ok && p != ""
}

type searchResult struct {
	Total int64
	Items []searchItem
}

type searchItem struct {
	Title     string
	Dated     string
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

func (k *kiwixClient) search(ctx context.Context, q string, books []string, start, count int) (searchResult, error) {
	v := url.Values{"pattern": {q}, "format": {"xml"}, "start": {strconv.Itoa(start)}, "pageLength": {strconv.Itoa(count)}}
	v["books.name"] = books
	resp, err := k.get(ctx, "/search", v)
	if err != nil {
		return searchResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode < 500 {
			return searchResult{}, upstreamError{resp.StatusCode}
		}
		return searchResult{}, fmt.Errorf("kiwix-serve search answered %d", resp.StatusCode)
	}
	var doc rss
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&doc); err != nil {
		return searchResult{}, fmt.Errorf("parsing kiwix search results: %w", err)
	}
	out := searchResult{Total: doc.Channel.Total}
	for _, it := range doc.Channel.Items {
		u, err := url.Parse(it.Link)
		if err != nil {
			continue
		}
		rest, ok := strings.CutPrefix(u.Path, "/kiwix/content/")
		dated, path, ok2 := strings.Cut(rest, "/")
		if !ok || !ok2 {
			continue
		}
		wc, _ := strconv.ParseInt(strings.NewReplacer(",", "", ".", "", " ", "").Replace(it.WordCount), 10, 64)
		out.Items = append(out.Items, searchItem{Title: it.Title, Dated: dated, Path: path, Snippet: snippetPolicy.Sanitize(strings.TrimSpace(it.Description)), WordCount: wc})
	}
	return out, nil
}

// suggest is kiwix-serve's own title suggestion, used for books without a
// title index. Its JSON strings are HTML-escaped.
func (k *kiwixClient) suggest(ctx context.Context, dated, term string, count int) ([]kiwixSuggestion, error) {
	resp, err := k.get(ctx, "/suggest", url.Values{"content": {dated}, "term": {term}, "count": {strconv.Itoa(count)}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kiwix-serve suggest answered %d", resp.StatusCode)
	}
	var items []kiwixSuggestion
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&items); err != nil {
		return nil, err
	}
	out := items[:0]
	for _, it := range items {
		if it.Kind != "path" || it.Path == "" {
			continue // "containing …" full-text search shortcuts
		}
		it.Value, it.Path = html.UnescapeString(it.Value), html.UnescapeString(it.Path)
		out = append(out, it)
	}
	return out, nil
}

// snippetPolicy keeps only kiwix-serve's <b> highlights in search snippets:
// they're ZIM text, and the UI renders them as HTML on Lorehouse's origin.
var snippetPolicy = bluemonday.NewPolicy().AllowElements("b")

type kiwixSuggestion struct {
	Value string `json:"value"`
	Kind  string `json:"kind"`
	Path  string `json:"path"`
}

// random returns the path of a random article.
func (k *kiwixClient) random(ctx context.Context, dated string) (string, error) {
	resp, err := k.get(ctx, "/random", url.Values{"content": {dated}})
	if err != nil {
		return "", err
	}
	_ = resp.Body.Close()
	if p, ok := contentPath(resp.Header.Get("Location"), dated); ok && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return p, nil
	}
	return "", fmt.Errorf("kiwix-serve random answered %d", resp.StatusCode)
}
