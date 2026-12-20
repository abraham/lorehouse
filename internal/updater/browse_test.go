// SPDX-License-Identifier: MIT

package updater

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBrowseAndFacets(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		files := map[string]string{
			"/catalog/v2/entries":    "testdata/opds-browse.xml",
			"/catalog/v2/languages":  "testdata/opds-languages.xml",
			"/catalog/v2/categories": "testdata/opds-categories.xml",
		}
		if r.URL.Path == "/catalog/v2/entries" {
			query = r.URL.RawQuery
		}
		http.ServeFile(w, r, files[r.URL.Path])
	}))
	defer srv.Close()
	catalog := srv.URL + "/catalog/v2/entries"

	page, err := Browse(t.Context(), srv.Client(), catalog, BrowseQuery{Query: "knots", Lang: "eng", Count: 500})
	if err != nil {
		t.Fatal(err)
	}
	if query != "count=100&lang=eng&q=knots&start=0" {
		t.Errorf("query = %s", query)
	}
	e := page.Entries[0]
	if page.Total != 2 || len(page.Entries) != 2 || e.Name != "wikipedia_en_knots" || e.Flavour != "maxi" || e.Date != "2026-10-18" ||
		e.SizeBytes != 14094336 || e.ArticleCount != 1735 || len(e.Tags) != 1 || e.Tags[0] != "wikipedia" || e.Category != "wikipedia" {
		t.Errorf("page = %+v", page)
	}

	f, err := CatalogFacets(t.Context(), srv.Client(), catalog)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Languages) != 3 || f.Languages[0].Name != "Abkhazian" || f.Languages[0].Code != "abk" || f.Languages[0].Count != 2 {
		t.Errorf("languages = %+v", f.Languages)
	}
	if len(f.Categories) != 19 || f.Categories[0] != "books" {
		t.Errorf("categories = %v", f.Categories)
	}
}
