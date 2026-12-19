// SPDX-License-Identifier: MIT

// Package server wires the HTTP router and middleware.
package server

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/abraham/lorehouse/internal/config"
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
}

// Route groups label metrics, logs, rate limits and write deadlines.
const (
	groupHealth       = "health"
	groupKiwixSearch  = "kiwix_search"
	groupKiwixSuggest = "kiwix_suggest"
	groupKiwixRaw     = "kiwix_raw"
	groupKiwix        = "kiwix"
	groupAssets       = "assets"
	groupAPI          = "api"
	groupApp          = "app"
)

func group(p string) string {
	switch {
	case p == "/healthz" || p == "/readyz":
		return groupHealth
	case strings.HasPrefix(p, "/kiwix/search"), strings.HasPrefix(p, "/kiwix/random"):
		return groupKiwixSearch
	case strings.HasPrefix(p, "/kiwix/suggest"):
		return groupKiwixSuggest
	case strings.HasPrefix(p, "/kiwix/raw/"):
		return groupKiwixRaw
	case p == "/kiwix" || strings.HasPrefix(p, "/kiwix/"):
		return groupKiwix
	case strings.HasPrefix(p, "/assets/"):
		return groupAssets
	case p == "/api" || strings.HasPrefix(p, "/api/"):
		return groupAPI
	}
	return groupApp
}

// burst lets a client spend a sixth of its per-minute allowance at once
// (at least 5), so paging through results or typing doesn't trip the limit.
func burst(perMinute int) int { return max(5, perMinute/6) }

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
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	mux.Handle("/", newSPA(o.UI))

	cfg := o.Config
	limits := map[string]*ratelimit.Limiter{
		groupKiwixSearch:  ratelimit.New(cfg.SearchRate, burst(cfg.SearchRate), 100_000),
		groupKiwixSuggest: ratelimit.New(cfg.SuggestRate, burst(cfg.SuggestRate), 100_000),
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
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
