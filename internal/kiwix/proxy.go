// SPDX-License-Identifier: MIT

package kiwix

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// SandboxCSP is set on every proxied response, replacing kiwix-serve's own
// policy (which allows same-origin). ZIM pages are third-party HTML on our
// origin; the sandbox gives them an opaque origin, so their scripts can't read
// our cookies or pass the Origin check on /api writes.
const SandboxCSP = "default-src 'self' data: blob: 'unsafe-inline' 'unsafe-eval'; frame-ancestors 'self'; sandbox allow-scripts allow-popups"

// allowed lists the first path segments under /kiwix/ that are forwarded.
// Everything else, including kiwix's own UI (/kiwix/, /viewer), is 404.
var allowed = map[string]bool{
	"catalog": true, // OPDS (public API)
	"search":  true, // full-text search (public API)
	"raw":     true, // raw ZIM entries (public API)
	"suggest": true, // private API, fallback only
	"content": true, // private API, "original view"
	"random":  true, // private API
	"skin":    true, // kiwix assets referenced by search pages
}

// Proxy forwards allowlisted /kiwix/ requests to kiwix-serve.
type Proxy struct {
	rp      *httputil.ReverseProxy
	ready   func() bool
	catalog func() *Catalog
	log     *slog.Logger
}

type proxyInfo struct {
	alias  bool // an undated name was rewritten to its newest version
	raw    bool // /raw/ of a dated collection: immutable
	random bool // a fresh redirect every time
}

type infoKey struct{}

func NewProxy(addr string, ready func() bool, catalog func() *Catalog, log *slog.Logger) *Proxy {
	target := &url.URL{Scheme: "http", Host: addr}
	p := &Proxy{ready: ready, catalog: catalog, log: log}
	p.rp = &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			// A page pulls dozens of images at once; reuse loopback connections
			// instead of opening one per request (the default keeps 2).
			MaxIdleConnsPerHost: 64,
			IdleConnTimeout:     90 * time.Second,
			// A wedged kiwix-serve answers 502 instead of holding requests open.
			ResponseHeaderTimeout: time.Minute,
		},
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
		},
		ModifyResponse: func(resp *http.Response) error {
			h := resp.Header
			h.Set("Content-Security-Policy", SandboxCSP)
			h.Del("Set-Cookie")
			info, _ := resp.Request.Context().Value(infoKey{}).(proxyInfo)
			switch {
			case info.random:
				h.Set("Cache-Control", "no-store")
			case resp.StatusCode != http.StatusOK:
				// Keep kiwix-serve's own headers on errors and redirects.
			case info.alias:
				h.Set("Cache-Control", "public, max-age=60")
			case info.raw:
				h.Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.log.Warn("kiwix proxy error", "path", r.URL.Path, "err", err)
			unavailable(w, http.StatusBadGateway)
		},
	}
	return p
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), Root+"/")
	seg, tail, _ := strings.Cut(rest, "/")
	if !ok || !allowed[seg] || hasDotSegment(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	if !p.ready() {
		unavailable(w, http.StatusServiceUnavailable)
		return
	}

	out := r.Clone(r.Context())
	info := proxyInfo{random: seg == "random"}
	cat := p.catalog()
	switch seg {
	case "content", "raw":
		// /kiwix/{content,raw}/<book>[/...]
		escCollection, after, hasAfter := strings.Cut(tail, "/")
		if collection, err := url.PathUnescape(escCollection); err == nil {
			if name, isAlias, ok := cat.Resolve(collection); ok {
				info.alias = isAlias
				info.raw = seg == "raw" && !isAlias
				ep := Root + "/" + seg + "/" + url.PathEscape(name)
				if hasAfter {
					ep += "/" + after
				}
				if path, err := url.PathUnescape(ep); err == nil {
					out.URL.Path, out.URL.RawPath = path, ep
				}
			}
		}
	default:
		// search, suggest and random name collections in the query string.
		q := out.URL.Query()
		changed := false
		for _, key := range []string{"content", "books.name"} {
			vals := q[key]
			for i, v := range vals {
				if name, isAlias, ok := cat.Resolve(v); ok && isAlias {
					vals[i] = name
					info.alias, changed = true, true
				}
			}
		}
		if changed {
			out.URL.RawQuery = q.Encode()
		}
	}
	out = out.WithContext(context.WithValue(out.Context(), infoKey{}, info))
	// The security-headers middleware set a default CSP; the proxied response carries its own.
	w.Header().Del("Content-Security-Policy")
	p.rp.ServeHTTP(w, out)
}

// hasDotSegment reports whether the decoded path has a "." or ".." segment.
// Encoded forms such as %2e%2e or ..%2F reach the proxy undecoded by the
// router, and could otherwise step outside the allowlisted prefix upstream.
func hasDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func unavailable(w http.ResponseWriter, code int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><meta charset="utf-8"><title>Starting up</title>` +
		`<h1>Lorehouse is starting up</h1><p>The content server isn't ready yet. Try again in a few seconds.</p></html>`))
}
