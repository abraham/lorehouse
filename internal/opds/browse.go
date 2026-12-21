// SPDX-License-Identifier: MIT

package opds

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// CatalogEntry is one collection in the upstream catalog: the newest file of a
// name and flavour.
type CatalogEntry struct {
	Name         string   `json:"name"`
	Flavour      string   `json:"flavour"`
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	Language     string   `json:"language"`
	Category     string   `json:"category"`
	Date         string   `json:"date"` // YYYY-MM-DD
	SizeBytes    int64    `json:"size_bytes"`
	ArticleCount int64    `json:"article_count"`
	Tags         []string `json:"tags"`
}

type CatalogPage struct {
	Total   int            `json:"total"`
	Start   int            `json:"start"`
	Entries []CatalogEntry `json:"entries"`
}

type BrowseQuery struct {
	Query, Lang, Category string
	Start, Count          int
}

type browseFeed struct {
	Total   int `xml:"totalResults"`
	Start   int `xml:"startIndex"`
	Entries []struct {
		Title        string `xml:"title"`
		Updated      string `xml:"updated"`
		Summary      string `xml:"summary"`
		Language     string `xml:"language"`
		Name         string `xml:"name"`
		Flavour      string `xml:"flavour"`
		Category     string `xml:"category"`
		Tags         string `xml:"tags"`
		ArticleCount int64  `xml:"articleCount"`
		Links        []struct {
			Rel    string `xml:"rel,attr"`
			Type   string `xml:"type,attr"`
			Length int64  `xml:"length,attr"`
		} `xml:"link"`
	} `xml:"entry"`
}

// Browse searches the upstream catalog (Settings → Packs).
func Browse(ctx context.Context, client *http.Client, catalog string, q BrowseQuery) (CatalogPage, error) {
	u, err := url.Parse(catalog)
	if err != nil {
		return CatalogPage{}, err
	}
	v := u.Query()
	for k, val := range map[string]string{"q": q.Query, "lang": q.Lang, "category": q.Category} {
		if val != "" {
			v.Set(k, val)
		}
	}
	v.Set("start", strconv.Itoa(max(q.Start, 0)))
	v.Set("count", strconv.Itoa(min(max(q.Count, 1), 100)))
	u.RawQuery = v.Encode()
	body, err := get(ctx, client, u.String(), 8<<20)
	if err != nil {
		return CatalogPage{}, fmt.Errorf("catalog: %w", err)
	}
	var f browseFeed
	if err := xml.Unmarshal(body, &f); err != nil {
		return CatalogPage{}, fmt.Errorf("catalog: %w", err)
	}
	page := CatalogPage{Total: f.Total, Start: f.Start, Entries: []CatalogEntry{}}
	for _, e := range f.Entries {
		ce := CatalogEntry{Name: e.Name, Flavour: e.Flavour, Title: e.Title, Summary: strings.TrimSpace(e.Summary),
			Language: e.Language, Category: e.Category, ArticleCount: e.ArticleCount, Tags: []string{}}
		if len(e.Updated) >= 10 {
			ce.Date = e.Updated[:10]
		}
		for _, l := range e.Links {
			if l.Type == "application/x-zim" {
				ce.SizeBytes = l.Length
			}
		}
		for _, t := range strings.Split(e.Tags, ";") {
			if t != "" && !strings.HasPrefix(t, "_") {
				ce.Tags = append(ce.Tags, t)
			}
		}
		page.Entries = append(page.Entries, ce)
	}
	return page, nil
}

type Language struct {
	Code  string `json:"code"` // ISO 639-3
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type Facets struct {
	Languages  []Language `json:"languages"`
	Categories []string   `json:"categories"`
}

// CatalogFacets lists the catalog's languages (with collection counts) and
// categories, from the feeds next to its entries feed.
func CatalogFacets(ctx context.Context, client *http.Client, catalog string) (Facets, error) {
	u, err := url.Parse(catalog)
	if err != nil {
		return Facets{}, err
	}
	sibling := func(name string) string {
		s := *u
		s.Path, s.RawQuery = strings.TrimSuffix(u.Path, "/entries")+"/"+name, ""
		return s.String()
	}
	var langs struct {
		Entries []struct {
			Title string `xml:"title"`
			Code  string `xml:"http://purl.org/dc/terms/ language"`
			Count int    `xml:"http://purl.org/syndication/thread/1.0 count"`
		} `xml:"entry"`
	}
	var cats struct {
		Entries []struct {
			Title string `xml:"title"`
		} `xml:"entry"`
	}
	for name, v := range map[string]any{"languages": &langs, "categories": &cats} {
		body, err := get(ctx, client, sibling(name), 4<<20)
		if err != nil {
			return Facets{}, fmt.Errorf("catalog %s: %w", name, err)
		}
		if err := xml.Unmarshal(body, v); err != nil {
			return Facets{}, fmt.Errorf("catalog %s: %w", name, err)
		}
	}
	f := Facets{Languages: []Language{}, Categories: []string{}}
	for _, l := range langs.Entries {
		f.Languages = append(f.Languages, Language{Code: l.Code, Name: l.Title, Count: l.Count})
	}
	for _, c := range cats.Entries {
		f.Categories = append(f.Categories, c.Title)
	}
	slices.SortFunc(f.Languages, func(a, b Language) int { return strings.Compare(a.Name, b.Name) })
	slices.Sort(f.Categories)
	return f, nil
}
