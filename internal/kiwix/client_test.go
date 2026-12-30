// SPDX-License-Identifier: MIT

package kiwix

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// fakeServeHTTP answers the way kiwix-serve does under /kiwix.
func fakeServeHTTP(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/kiwix/raw/b_2026-10/content/Caf%C3%A9_au_lait":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, "<p>café</p>")
		case "/kiwix/raw/b_2026-10/content/Coffee_milk": // a redirect entry
			http.Redirect(w, r, "/kiwix/content/b_2026-10/Caf%C3%A9_au_lait", http.StatusFound)
		case "/kiwix/raw/b_2026-10/content/I/cup.png":
			w.Header().Set("Content-Type", "image/png")
		case "/kiwix/raw/b_2026-10/content/Loop":
			http.Redirect(w, r, "/kiwix/content/b_2026-10/Loop", http.StatusFound)
		case "/kiwix/search":
			q := r.URL.Query()
			if q.Get("pattern") == "refused" {
				http.Error(w, "no full-text index", http.StatusBadRequest)
				return
			}
			_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss xmlns:opensearch="http://a9.com/-/spec/opensearch/1.1/"><channel>
<opensearch:totalResults>1234</opensearch:totalResults>
<item><title>Café au lait</title><link>/kiwix/content/%s/Caf%%C3%%A9_au_lait</link>
<description> the &lt;b&gt;café&lt;/b&gt; </description><wordCount>1,541</wordCount></item>
<item><title>Elsewhere</title><link>https://example.com/x</link></item>
</channel></rss>`, q["books.name"][0])
		case "/kiwix/suggest":
			_, _ = fmt.Fprint(w, `[{"value":"Caf&eacute; au lait","kind":"path","path":"Caf&eacute;_au_lait"},
				{"value":"containing café","kind":"pattern"}]`)
		case "/kiwix/content/b_2026-10":
			http.Redirect(w, r, "/kiwix/content/b_2026-10/A/Main_Page", http.StatusFound)
		case "/kiwix/content/odd_2026-10":
			w.WriteHeader(http.StatusOK)
		case "/kiwix/random":
			http.Redirect(w, r, "/kiwix/content/"+r.URL.Query().Get("content")+"/Tea", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return NewClient(u.Host, nil)
}

func TestClientRaw(t *testing.T) {
	c := fakeServeHTTP(t)
	body, final, err := c.Raw(t.Context(), "b_2026-10", "Coffee_milk")
	if err != nil || string(body) != "<p>café</p>" || final != "Café_au_lait" {
		t.Fatalf("Raw through a redirect = %q %q %v", body, final, err)
	}
	for entry, want := range map[string]error{"Nope": ErrNotFound, "I/cup.png": ErrNotHTML} {
		if _, _, err := c.Raw(t.Context(), "b_2026-10", entry); !errors.Is(err, want) {
			t.Errorf("Raw(%s) = %v, want %v", entry, err, want)
		}
	}
	if _, _, err := c.Raw(t.Context(), "b_2026-10", "Loop"); err == nil || !strings.Contains(err.Error(), "too many redirects") {
		t.Errorf("Raw of a redirect loop = %v", err)
	}
}

func TestClientSearch(t *testing.T) {
	c := fakeServeHTTP(t)
	res, err := c.Search(t.Context(), "café", []string{"b_2026-10"}, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := SearchItem{Title: "Café au lait", Version: "b_2026-10", Path: "Café_au_lait", Snippet: "the <b>café</b>", WordCount: 1541}
	if res.Total != 1234 || len(res.Items) != 1 || res.Items[0] != want {
		t.Errorf("Search = %+v, want total 1234 and %+v (a link outside /kiwix/content dropped)", res, want)
	}
	if _, err := c.Search(t.Context(), "refused", []string{"b_2026-10"}, 0, 10); !errors.As(err, new(UpstreamError)) {
		t.Errorf("a 400 from kiwix-serve = %v, want UpstreamError", err)
	}
}

func TestClientSuggestAndRandom(t *testing.T) {
	c := fakeServeHTTP(t)
	got, err := c.Suggest(t.Context(), "b_2026-10", "caf", 5)
	if err != nil || len(got) != 1 || got[0].Value != "Café au lait" || got[0].Path != "Café_au_lait" {
		t.Errorf("Suggest = %+v %v, want the one title, unescaped, without the full-text shortcut", got, err)
	}
	if p, err := c.Random(t.Context(), "b_2026-10"); err != nil || p != "Tea" {
		t.Errorf("Random = %q %v", p, err)
	}
}

func TestClientMainPage(t *testing.T) {
	c := fakeServeHTTP(t)
	if p, err := c.MainPage(t.Context(), "b_2026-10"); err != nil || p != "A/Main_Page" {
		t.Errorf("MainPage = %q %v, want the redirect's path with its namespace", p, err)
	}
	if _, err := c.MainPage(t.Context(), "gone_2026-10"); !errors.Is(err, ErrNotFound) {
		t.Errorf("MainPage of a missing version = %v, want ErrNotFound", err)
	}
	if _, err := c.MainPage(t.Context(), "odd_2026-10"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("MainPage without a redirect = %v, want an error", err)
	}
}

func TestRawPath(t *testing.T) {
	if got := RawPath("b_2026-10", "I/a b?.png"); got != "/kiwix/raw/b_2026-10/content/I/a%20b%3F.png" {
		t.Errorf("RawPath = %q", got)
	}
}

func TestClientHasZIMDecodesNames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<feed><entry><link type="text/html" href="/kiwix/content/r%26b_%D0%B9"/></entry></feed>`))
	}))
	defer srv.Close()
	c := NewClient(strings.TrimPrefix(srv.URL, "http://"), nil)
	for name, want := range map[string]bool{"r&b_й": true, "r%26b_%D0%B9": false} {
		if got, err := c.HasZIM(t.Context(), name); err != nil || got != want {
			t.Errorf("HasZIM(%q) = %v, %v, want %v", name, got, err, want)
		}
	}
}
