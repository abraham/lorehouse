// SPDX-License-Identifier: MIT

package content

import (
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

//go:embed openapi.json
var openAPI []byte

// Handler serves /api/v1/. Everything is public, read-only and open to other
// origins without credentials.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/books", s.handleBooks)
	mux.HandleFunc("GET /api/v1/suggest", s.handleSuggest)
	mux.HandleFunc("GET /api/v1/search", s.handleSearch)
	mux.HandleFunc("GET /api/v1/article/{book}/{path...}", s.handleArticle)
	mux.HandleFunc("GET /api/v1/random", s.handleRandom)
	mux.HandleFunc("GET /api/v1/openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(openAPI)
	})
	mux.HandleFunc("OPTIONS /api/v1/", func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Methods", "GET, HEAD")
		h.Set("Access-Control-Allow-Headers", "If-None-Match")
		h.Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD, OPTIONS")
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Expose-Headers", "ETag")
		mux.ServeHTTP(w, r)
	})
}

func (s *Service) handleBooks(w http.ResponseWriter, _ *http.Request) {
	books := s.Books()
	if books == nil {
		books = []BookInfo{}
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{"books": books})
}

func (s *Service) handleSuggest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := intParam(q.Get("limit"), 10)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.Suggest(r.Context(), q.Get("q"), q["book"], limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	if q.Get("format") == "opensearch" {
		// https://github.com/dewitt/opensearch/blob/master/mediawiki/Specifications/OpenSearch/Extensions/Suggestions/1.1/Draft%201.wiki
		titles, descs, urls := []string{}, []string{}, []string{}
		base := strings.TrimSuffix(s.cfg.PublicURL.String(), "/")
		for _, sg := range res {
			titles = append(titles, sg.Title)
			descs = append(descs, "")
			urls = append(urls, base+sg.URL)
		}
		w.Header().Set("Content-Type", "application/x-suggestions+json")
		_ = json.NewEncoder(w).Encode([]any{q.Get("q"), titles, descs, urls})
		return
	}
	if res == nil {
		res = []Suggestion{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"query": q.Get("q"), "results": res})
}

func (s *Service) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	start, err := intParam(q.Get("start"), 0)
	if err == nil {
		var count int
		if count, err = intParam(q.Get("count"), 20); err == nil {
			var res SearchResults
			if res, err = s.Search(r.Context(), q.Get("q"), q["book"], q.Get("lang"), start, count); err == nil {
				w.Header().Set("Cache-Control", "public, max-age=60")
				writeJSON(w, http.StatusOK, res)
				return
			}
		}
	}
	s.fail(w, r, err)
}

func (s *Service) handleArticle(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	format, sec := q.Get("format"), q.Get("section")
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "markdown" && format != "html" {
		s.fail(w, r, clientErr(http.StatusBadRequest, "format must be json, markdown or html"))
		return
	}
	book, path := r.PathValue("book"), r.PathValue("path")
	// Everything the ETag depends on is known before fetching, so a
	// revalidation never touches kiwix-serve.
	target, err := s.articleTarget(book, path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tag := etag(target.name, target.dated, path, format, sec)
	h := w.Header()
	h.Set("ETag", tag)
	if target.name == target.dated {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=60")
	}
	if etagMatches(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	a, err := s.Article(r.Context(), book, path)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	switch format {
	case "markdown":
		md, err := s.Markdown(a, sec)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		h.Set("Content-Type", "text/markdown; charset=utf-8")
		_, _ = w.Write([]byte(md))
	case "html":
		body := a.HTML
		if sec != "" {
			var ok bool
			if body, ok = a.Section(sec); !ok {
				s.fail(w, r, clientErr(http.StatusNotFound, "no section %q", sec))
				return
			}
		}
		h.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	default:
		out := struct {
			ArticleResult
			Section string `json:"section,omitempty"`
			HTML    string `json:"html"`
		}{ArticleResult: a, Section: sec, HTML: a.HTML}
		if sec != "" {
			var ok bool
			if out.HTML, ok = a.Section(sec); !ok {
				s.fail(w, r, clientErr(http.StatusNotFound, "no section %q", sec))
				return
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Service) handleRandom(w http.ResponseWriter, r *http.Request) {
	res, err := s.Random(r.Context(), r.URL.Query().Get("book"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// OpenSearch serves /opensearch.xml, so browsers can add Lorehouse as a
// search engine with address-bar suggestions.
func (s *Service) OpenSearch(w http.ResponseWriter, _ *http.Request) {
	base := strings.TrimSuffix(s.cfg.PublicURL.String(), "/")
	type urlT struct {
		Type     string `xml:"type,attr"`
		Method   string `xml:"method,attr"`
		Template string `xml:"template,attr"`
	}
	doc := struct {
		XMLName       xml.Name `xml:"http://a9.com/-/spec/opensearch/1.1/ OpenSearchDescription"`
		ShortName     string   `xml:"ShortName"`
		Description   string   `xml:"Description"`
		InputEncoding string   `xml:"InputEncoding"`
		Image         struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"Image"`
		URLs []urlT `xml:"Url"`
	}{
		ShortName:     "Lorehouse",
		Description:   "Search your offline library",
		InputEncoding: "UTF-8",
		URLs: []urlT{
			{Type: "text/html", Method: "get", Template: base + "/search?q={searchTerms}"},
			{Type: "application/x-suggestions+json", Method: "get", Template: base + "/api/v1/suggest?format=opensearch&q={searchTerms}"},
		},
	}
	doc.Image.Type, doc.Image.Value = "image/svg+xml", base+"/favicon.svg"
	w.Header().Set("Content-Type", "application/opensearchdescription+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	_ = enc.Encode(doc)
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Del("ETag")
	var e *Error
	switch {
	case errors.As(err, &e):
		if e.Status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "5")
		}
		writeJSON(w, e.Status, map[string]string{"error": e.Msg})
	case r.Context().Err() != nil:
		// The client went away.
	default:
		s.cfg.Log.Error("content API", "path", r.URL.Path, "err", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "the content server failed; try again"})
	}
}

// etagMatches reports whether an If-None-Match header lists tag, weakly compared.
func etagMatches(header, tag string) bool {
	for t := range strings.SplitSeq(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == tag || t == "*" {
			return true
		}
	}
	return false
}

func intParam(v string, def int) (int, error) {
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, clientErr(http.StatusBadRequest, "%q is not a number", v)
	}
	return n, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	if w.Header().Get("Cache-Control") == "" || code >= 400 {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
