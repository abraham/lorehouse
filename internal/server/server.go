// SPDX-License-Identifier: MIT

// Package server wires the HTTP router and middleware.
package server

import (
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/metrics"
	"github.com/abraham/lorehouse/internal/ratelimit"
	"github.com/abraham/lorehouse/internal/realip"
)

type Options struct {
	Config  config.Config
	Log     *slog.Logger
	Metrics *metrics.Metrics
	Kiwix   http.Handler // allowlisted kiwix-serve proxy for /kiwix/
	Ready   func() bool  // kiwix-serve is up
	UI      fs.FS        // SPA build: index.html, assets/, root files
	Auth    *auth.Auth   // sign-in, sessions and guards; may have sign-in disabled
	// Content serves /api/v1/ and OpenSearch /opensearch.xml; nil answers 404.
	Content    http.Handler
	OpenSearch http.HandlerFunc
	// Me serves /api/me and /api/me/* (behind the user guard); nil answers 404.
	Me http.Handler
	// MCP serves /mcp, with its own limits; nil answers 404.
	MCP http.Handler
	// Admin serves the rest of /api/admin/ (behind the admin guard); nil answers 404.
	Admin http.Handler
}

// Route groups label metrics and logs, and set rate limits and write
// deadlines. Every route is registered with one (see router.handle).
const (
	groupHealth   = "health"
	groupSearch   = "search"  // full-text search and random, through the API or kiwix
	groupSuggest  = "suggest" // title suggestions, through the API or kiwix
	groupArticle  = "article" // cleaned articles; the original view under /kiwix isn't processed
	groupPrefetch = "article_prefetch"
	groupKiwixRaw = "kiwix_raw"
	groupKiwix    = "kiwix"
	groupAssets   = "assets"
	groupAuth     = "auth"
	// No limit of its own, only the one every request has: every call comes
	// from the provider's IP, a burst of sign-outs must not be dropped, and
	// the logout token is signed.
	groupBackchannel = "auth_backchannel"
	groupAPIMe       = "api_me"
	groupAPIAdmin    = "api_admin"
	groupAPIContent  = "api_v1"
	groupAPI         = "api"
	groupMCP         = "mcp"
	groupApp         = "app"
	groupUnrouted    = "unrouted" // answered by the mux itself, such as a redirect to a clean path
	groupAll         = "all"      // over the limit every request counts against, before routing
)

// router registers each route with its group.
type router struct {
	mux     *http.ServeMux
	limits  map[string]*ratelimit.IP
	metrics *metrics.Metrics
}

func (rt *router) handle(group string, h http.Handler, patterns ...string) {
	g := grouped(group, h, rt.limits, rt.metrics)
	for _, p := range patterns {
		rt.mux.Handle(p, g)
	}
}

// burst lets a client spend a sixth of its per-minute allowance at once
// (at least 5), so paging through results or typing doesn't trip the limit.
func burst(perMinute int) int { return max(5, perMinute/6) }

// methods dispatches by HTTP method and answers 405 with Allow otherwise.
// It's needed because the catch-all "/" route would otherwise take requests
// for a known path with the wrong method. HEAD is served by GET.
type methods map[string]http.HandlerFunc

func (m methods) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	if h, ok := m[method]; ok {
		h(w, r)
		return
	}
	allow := make([]string, 0, len(m))
	for k := range m {
		allow = append(allow, k)
	}
	slices.Sort(allow)
	w.Header().Set("Allow", strings.Join(allow, ", "))
	httpjson.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
}

// New returns the full handler: recover → realIP → log → security headers →
// rate limit for every request → body limit → routes, each with its group's
// deadline and its own rate limit, if it has one.
func New(o Options) http.Handler {
	cfg := o.Config
	rt := &router{mux: http.NewServeMux(), metrics: o.Metrics, limits: map[string]*ratelimit.IP{
		groupSearch:  ratelimit.NewIP(cfg.SearchRate, burst(cfg.SearchRate), 100_000),
		groupSuggest: ratelimit.NewIP(cfg.SuggestRate, burst(cfg.SuggestRate), 100_000),
		groupArticle: ratelimit.NewIP(cfg.ArticleRate, burst(cfg.ArticleRate), 100_000),
		// The reader's hover prefetches get their own bucket, so they can't use
		// up the allowance a click needs. Sending the header only buys a client
		// a second bucket of the same size.
		groupPrefetch: ratelimit.NewIP(cfg.ArticleRate, burst(cfg.ArticleRate), 100_000),
		groupAuth:     ratelimit.NewIP(cfg.AuthRate, burst(cfg.AuthRate), 100_000),
	}}

	rt.handle(groupHealth, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpjson.Write(w, http.StatusOK, map[string]string{"status": "ok"})
	}), "GET /healthz")
	rt.handle(groupHealth, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if o.Ready() {
			httpjson.Write(w, http.StatusOK, map[string]string{"status": "ready"})
			return
		}
		httpjson.Write(w, http.StatusServiceUnavailable, map[string]string{"status": "starting"})
	}), "GET /readyz")

	// kiwix-serve, through the allowlisting proxy. Search and suggestions
	// share their buckets with the content API's.
	k := kiwix.Root
	rt.handle(groupKiwix, o.Kiwix, k+"/")
	rt.handle(groupKiwix, http.NotFoundHandler(), k)
	rt.handle(groupSearch, o.Kiwix, k+"/search", k+"/search/", k+"/random", k+"/random/")
	rt.handle(groupSuggest, o.Kiwix, k+"/suggest", k+"/suggest/")
	rt.handle(groupKiwixRaw, o.Kiwix, k+"/raw/")

	notFound := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpjson.WriteError(w, http.StatusNotFound, "not found")
	})
	rt.handle(groupAPI, notFound, "/api/")
	if o.Content != nil {
		rt.handle(groupAPIContent, o.Content, "/api/v1/")
		rt.handle(groupSearch, o.Content, "/api/v1/search", "/api/v1/random")
		rt.handle(groupSuggest, o.Content, "/api/v1/suggest")
		article, prefetch := grouped(groupArticle, o.Content, rt.limits, rt.metrics), grouped(groupPrefetch, o.Content, rt.limits, rt.metrics)
		rt.mux.Handle("/api/v1/article/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Purpose") == "prefetch" {
				prefetch.ServeHTTP(w, r)
				return
			}
			article.ServeHTTP(w, r)
		}))
	}
	if o.MCP != nil {
		rt.handle(groupMCP, o.MCP, "/mcp")
	}
	if o.OpenSearch != nil {
		rt.handle(groupApp, methods{http.MethodGet: o.OpenSearch}, "/opensearch.xml")
	}

	a := o.Auth
	rt.handle(groupAuth, methods{http.MethodGet: a.Login}, "/auth/login")
	rt.handle(groupAuth, methods{http.MethodGet: a.Callback}, "/auth/callback")
	rt.handle(groupAuth, methods{http.MethodPost: a.Logout}, "/auth/logout")
	rt.handle(groupAuth, notFound, "/auth/")
	rt.handle(groupBackchannel, methods{http.MethodPost: a.Backchannel}, "/auth/backchannel-logout")

	var meAPI http.Handler = notFound
	if o.Me != nil {
		meAPI = o.Me
	}
	rt.handle(groupAPIMe, a.RequireUser(meAPI, true), "/api/me", "/api/me/")
	var adminAPI http.Handler = notFound
	if o.Admin != nil {
		adminAPI = o.Admin
	}
	rt.handle(groupAPIAdmin, a.RequireAdmin(adminAPI, true), "/api/admin/")

	app := newSPA(o.UI, cfg.PublicURL.Scheme+"://"+cfg.PublicURL.Host)
	rt.handle(groupAssets, app, "/assets/")
	rt.handle(groupApp, a.RequireUser(app, false), "/me", "/me/")
	rt.handle(groupApp, a.RequireAdmin(app, false), "/settings", "/settings/")
	rt.handle(groupApp, app, "/")

	var h http.Handler = rt.mux
	h = bodyLimitMiddleware(h)
	h = limitMiddleware(h, ratelimit.NewIP(cfg.RequestRate, burst(cfg.RequestRate), 100_000), o.Metrics)
	h = headersMiddleware(h, cfg.PublicURL.Scheme == "https")
	h = logMiddleware(h, o.Log, o.Metrics)
	h = realip.New(cfg.TrustedProxies).Middleware(h)
	h = recoverMiddleware(h, o.Log)
	return h
}
