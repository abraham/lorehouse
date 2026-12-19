// SPDX-License-Identifier: MIT

// Package server wires the HTTP router and middleware.
package server

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/metrics"
	"github.com/abraham/lorehouse/internal/ratelimit"
	"github.com/abraham/lorehouse/internal/realip"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
	"github.com/abraham/lorehouse/internal/updater"
)

type Options struct {
	Config  config.Config
	Log     *slog.Logger
	Metrics *metrics.Metrics
	Kiwix   http.Handler // allowlisted kiwix-serve proxy for /kiwix/
	Ready   func() bool  // kiwix-serve is up
	UI      fs.FS        // SPA build: index.html, assets/, root files
	Auth    *auth.Auth   // sign-in, sessions and guards; may have sign-in disabled
	Store   *store.Store // nil only when sign-in is disabled
	Updater Updater      // nil hides the update endpoints' data
	// Content serves /api/v1/ and OpenSearch /opensearch.xml; nil answers 404.
	Content    http.Handler
	OpenSearch http.HandlerFunc
	// Me serves signed-in users' data under /api/me/; nil answers 404.
	Me MeAPI
	// MCP serves /mcp, with its own limits; nil answers 404.
	MCP http.Handler
	// Settings are the runtime settings edited under /api/admin/settings.
	Settings *settings.Store
}

// MeAPI is the user data API; DeleteMe serves DELETE /api/me.
type MeAPI interface {
	http.Handler
	DeleteMe(http.ResponseWriter, *http.Request)
}

// Updater is the part of the updater the admin API uses.
type Updater interface {
	Trigger(trigger string) error
	Status() updater.Status
}

// Route groups label metrics, logs, rate limits and write deadlines.
const (
	groupHealth      = "health"
	groupSearch      = "search"  // full-text search and random, through the API or kiwix
	groupSuggest     = "suggest" // title suggestions, through the API or kiwix
	groupKiwixRaw    = "kiwix_raw"
	groupKiwix       = "kiwix"
	groupAssets      = "assets"
	groupAuth        = "auth"
	groupBackchannel = "auth_backchannel"
	groupAPIMe       = "api_me"
	groupAPIAdmin    = "api_admin"
	groupAPIContent  = "api_v1"
	groupAPI         = "api"
	groupMCP         = "mcp"
	groupApp         = "app"
)

func group(p string) string {
	switch {
	case p == "/healthz" || p == "/readyz":
		return groupHealth
	case strings.HasPrefix(p, "/kiwix/search"), strings.HasPrefix(p, "/kiwix/random"),
		p == "/api/v1/search", p == "/api/v1/random":
		return groupSearch
	case strings.HasPrefix(p, "/kiwix/suggest"), p == "/api/v1/suggest":
		return groupSuggest
	case strings.HasPrefix(p, "/kiwix/raw/"):
		return groupKiwixRaw
	case p == "/kiwix" || strings.HasPrefix(p, "/kiwix/"):
		return groupKiwix
	case strings.HasPrefix(p, "/assets/"):
		return groupAssets
	case p == "/auth/backchannel-logout":
		// Not rate limited: every call comes from the provider's IP, a burst of
		// sign-outs must not be dropped, and the logout token is signed.
		return groupBackchannel
	case p == "/auth" || strings.HasPrefix(p, "/auth/"):
		return groupAuth
	case p == "/api/me" || strings.HasPrefix(p, "/api/me/"):
		return groupAPIMe
	case p == "/api/admin" || strings.HasPrefix(p, "/api/admin/"):
		return groupAPIAdmin
	case strings.HasPrefix(p, "/api/v1/"):
		return groupAPIContent
	case p == "/mcp":
		return groupMCP
	case p == "/api" || strings.HasPrefix(p, "/api/"):
		return groupAPI
	}
	return groupApp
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
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

// New returns the full handler: recover → realIP → log → security headers → limits → routes.
func New(o Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if o.Ready() {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "starting"})
	})
	mux.Handle("/kiwix/", o.Kiwix)
	mux.Handle("/kiwix", http.NotFoundHandler())
	notFound := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	mux.Handle("/api/", notFound)
	if o.Content != nil {
		mux.Handle("/api/v1/", o.Content)
	}
	if o.MCP != nil {
		mux.Handle("/mcp", o.MCP)
	}
	if o.OpenSearch != nil {
		mux.Handle("/opensearch.xml", methods{http.MethodGet: o.OpenSearch})
	}

	a, acc := o.Auth, &account{store: o.Store, cfg: o.Config, log: o.Log, updater: o.Updater, settings: o.Settings}
	mux.Handle("/auth/login", methods{http.MethodGet: a.Login})
	mux.Handle("/auth/callback", methods{http.MethodGet: a.Callback})
	mux.Handle("/auth/logout", methods{http.MethodPost: a.Logout})
	mux.Handle("/auth/backchannel-logout", methods{http.MethodPost: a.Backchannel})

	meRoutes := methods{http.MethodGet: acc.me}
	var meData http.Handler = notFound
	if o.Me != nil {
		meRoutes[http.MethodDelete] = o.Me.DeleteMe
		meData = o.Me
	}
	mux.Handle("/api/me", a.RequireUser(meRoutes, true))
	mux.Handle("/api/me/sessions/revoke-others", a.RequireUser(methods{http.MethodPost: acc.revokeOthers}, true))
	mux.Handle("/api/me/", a.RequireUser(meData, true))
	mux.Handle("/api/admin/whoami", a.RequireAdmin(methods{http.MethodGet: acc.whoami}, true))
	mux.Handle("/api/admin/sessions/revoke-all", a.RequireAdmin(methods{http.MethodPost: acc.revokeAll}, true))
	mux.Handle("/api/admin/update", a.RequireAdmin(methods{http.MethodPost: acc.runUpdate}, true))
	mux.Handle("/api/admin/status", a.RequireAdmin(methods{http.MethodGet: acc.status}, true))
	mux.Handle("/api/admin/settings", a.RequireAdmin(methods{http.MethodGet: acc.getSettings, http.MethodPut: acc.putSettings}, true))
	mux.Handle("/api/admin/", a.RequireAdmin(notFound, true))

	app := newSPA(o.UI)
	for _, p := range []string{"/me", "/me/"} {
		mux.Handle(p, a.RequireUser(app, false))
	}
	for _, p := range []string{"/settings", "/settings/"} {
		mux.Handle(p, a.RequireAdmin(app, false))
	}
	mux.Handle("/", app)

	cfg := o.Config
	limits := map[string]*ratelimit.Limiter{
		groupSearch:  ratelimit.New(cfg.SearchRate, burst(cfg.SearchRate), 100_000),
		groupSuggest: ratelimit.New(cfg.SuggestRate, burst(cfg.SuggestRate), 100_000),
		groupAuth:    ratelimit.New(cfg.AuthRate, burst(cfg.AuthRate), 100_000),
	}
	var h http.Handler = mux
	h = limitMiddleware(h, limits, o.Metrics)
	h = headersMiddleware(h, cfg.PublicURL.Scheme == "https")
	h = logMiddleware(h, o.Log, o.Metrics)
	h = realip.New(cfg.TrustedProxies).Middleware(h)
	h = recoverMiddleware(h, o.Log)
	return h
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
