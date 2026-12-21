// SPDX-License-Identifier: MIT

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// spaCSP is the strict policy for the app shell. Scripts and styles may come
// only from the build's /assets/, not from 'self': /kiwix/... serves
// ZIM-supplied JavaScript and CSS from the same origin. CSP needs a host to
// limit a path, so origin is PUBLIC_URL's. The reader's "original view"
// iframe loads /kiwix/content, which carries its own sandbox policy.
func spaCSP(origin string) string {
	assets := origin + "/assets/"
	return "default-src 'self'; script-src " + assets + "; style-src " + assets + "; img-src 'self' data:; font-src 'self'; " +
		"connect-src 'self'; frame-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

type spa struct {
	fsys  fs.FS
	csp   string
	etags sync.Map // file name -> ETag
}

func newSPA(fsys fs.FS, origin string) *spa { return &spa{fsys: fsys, csp: spaCSP(origin)} }

// isClientRoute reports whether p is rendered by the SPA's router.
func isClientRoute(p string) bool {
	if p == "/" || p == "/search" || p == "/collections" || p == "/developers" {
		return true
	}
	for _, prefix := range []string{"/wiki", "/me", "/settings"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func (s *spa) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/assets/"):
		// Vite content-hashes everything under assets/.
		s.serve(w, r, strings.TrimPrefix(p, "/"), "public, max-age=31536000, immutable")
	case isClientRoute(p):
		w.Header().Set("Content-Security-Policy", s.csp)
		s.serve(w, r, "index.html", "no-cache")
	case strings.Count(p, "/") == 1 && p != "/index.html":
		// Unhashed root files such as favicon.ico and robots.txt.
		s.serve(w, r, strings.TrimPrefix(p, "/"), "public, max-age=3600")
	default:
		http.NotFound(w, r)
	}
}

// serve writes name, or its precompressed .br/.gz sibling when the client accepts it.
func (s *spa) serve(w http.ResponseWriter, r *http.Request, name, cacheControl string) {
	if !fs.ValidPath(name) || strings.HasSuffix(name, ".br") || strings.HasSuffix(name, ".gz") {
		http.NotFound(w, r)
		return
	}
	if info, err := fs.Stat(s.fsys, name); err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	file, encoding := name, ""
	for _, enc := range []struct{ token, ext string }{{"br", ".br"}, {"gzip", ".gz"}} {
		if accepts(r.Header.Get("Accept-Encoding"), enc.token) {
			if _, err := fs.Stat(s.fsys, name+enc.ext); err == nil {
				file, encoding = name+enc.ext, enc.token
				break
			}
		}
	}
	b, err := fs.ReadFile(s.fsys, file)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		h.Set("Content-Type", ct)
	}
	if encoding != "" {
		h.Set("Content-Encoding", encoding)
	}
	h.Add("Vary", "Accept-Encoding")
	h.Set("Cache-Control", cacheControl)
	h.Set("ETag", s.etag(file, b))
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
}

func (s *spa) etag(file string, b []byte) string {
	if v, ok := s.etags.Load(file); ok {
		return v.(string)
	}
	sum := sha256.Sum256(b)
	tag := `"` + base64.RawURLEncoding.EncodeToString(sum[:12]) + `"`
	s.etags.Store(file, tag)
	return tag
}

// accepts reports whether an Accept-Encoding header allows token (q > 0).
func accepts(header, token string) bool {
	for part := range strings.SplitSeq(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(name), token) {
			continue
		}
		q, ok := strings.CutPrefix(strings.TrimSpace(params), "q=")
		if !ok {
			return true
		}
		v, err := strconv.ParseFloat(q, 64)
		return err == nil && v > 0
	}
	return false
}
