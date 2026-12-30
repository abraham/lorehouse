// SPDX-License-Identifier: MIT

// Package admin serves /api/admin/*, the admins' API behind Settings: the
// dashboard status, live events (SSE), settings, the upstream catalog,
// update and download controls, versions, title indexes, notifications, logs
// and the audit trail. Every write is audited. Whoami and signing everyone
// out stay with the auth routes in package server.
package admin

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/disk"
	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/notify"
	"github.com/abraham/lorehouse/internal/opds"
	"github.com/abraham/lorehouse/internal/realip"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
	"github.com/abraham/lorehouse/internal/titleindex"
	"github.com/abraham/lorehouse/internal/updater"
)

type Updater interface {
	Trigger(trigger string) error
	Status() updater.Status
	Pause(file string) error
	Resume(file string) error
	Cancel(file string) error
	DeleteVersion(ctx context.Context, file string) error
	Pin(ctx context.Context, file string) error
	Unpin(ctx context.Context, file string) error
	Scan(ctx context.Context) (kiwix.Changes, error)
}

type Indexes interface {
	Get(urlName string) *titleindex.Index
	Building() (string, float64)
	Rebuild(zimPath string) // queued; the index manager builds it in the background
}

// Store is what the admin API needs from the database: the audit log, update
// runs, pins (to show them; the updater sets them), user counts and signing
// everyone out. *store.Store implements it.
type Store interface {
	Audit(ctx context.Context, userID int64, action, ip string, detail any, now time.Time) error
	AuditLog(ctx context.Context, limit int) ([]store.AuditEntry, error)
	Runs(ctx context.Context, limit int) ([]store.Run, error)
	Pins(ctx context.Context) (map[string]bool, error)
	UserStats(ctx context.Context) (store.UserStats, error)
	DeleteAllSessions(ctx context.Context) (int64, error)
}

type Config struct {
	Store    Store
	Settings *settings.Runtime
	Updater  Updater // nil: update controls answer 503
	Catalog  func() *kiwix.Catalog
	Indexes  Indexes // nil: no index status or rebuilds
	Notifier *notify.Notifier
	Logs     *LogBuffer
	Hub      *Hub
	// Allowed rechecks an event stream's session at every ping, so a stream
	// ends once its session does.
	Allowed func(*http.Request) bool
	DataDir string
	// TrustedProxies and AdminGroup are shown by whoami, for checking the
	// proxy setup and the groups claim.
	TrustedProxies []netip.Prefix
	AdminGroup     string
	Client         *http.Client // for the upstream catalog; nil: http.DefaultClient
	Log            *slog.Logger
}

type API struct {
	cfg         Config
	routes      http.Handler
	eventsEvery time.Duration // how often RunEvents polls; 1 s

	facetsMu sync.Mutex
	facets   *opds.Facets
	facetsAt time.Time
	facetsOf string
}

func New(cfg Config) *API {
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 30 * time.Second}
	}
	if cfg.Hub == nil {
		cfg.Hub = NewHub()
	}
	a := &API{cfg: cfg, eventsEvery: time.Second}
	m := http.NewServeMux()
	m.HandleFunc("GET /api/admin/status", a.status)
	m.HandleFunc("GET /api/admin/whoami", a.whoami)
	m.HandleFunc("POST /api/admin/sessions/revoke-all", a.revokeAll)
	m.Handle("GET /api/admin/events", cfg.Hub.Stream(cfg.Allowed))
	m.HandleFunc("GET /api/admin/settings", a.getSettings)
	m.HandleFunc("PUT /api/admin/settings", a.putSettings)
	m.HandleFunc("GET /api/admin/catalog", a.catalog)
	m.HandleFunc("GET /api/admin/catalog/facets", a.catalogFacets)
	m.HandleFunc("POST /api/admin/update", a.update)
	m.HandleFunc("POST /api/admin/downloads/{file}/{action}", a.download)
	m.HandleFunc("POST /api/admin/library/scan", a.scan)
	m.HandleFunc("POST /api/admin/versions/{file}/pin", a.pin)
	m.HandleFunc("POST /api/admin/versions/{file}/unpin", a.pin)
	m.HandleFunc("DELETE /api/admin/versions/{file}", a.deleteVersion)
	m.HandleFunc("POST /api/admin/index/{file}/rebuild", a.rebuildIndex)
	m.HandleFunc("POST /api/admin/notify/test", a.notifyTest)
	m.HandleFunc("GET /api/admin/logs", a.logs)
	m.HandleFunc("GET /api/admin/audit", a.audit)
	// Unmatched paths get the router's own 404, and known paths with the wrong method its 405 with Allow.
	a.routes = httpjson.Routes(m)
	return a
}

// ServeHTTP serves /api/admin/*. It must sit behind auth.RequireAdmin.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	}
	a.routes.ServeHTTP(w, r)
}

func (a *API) audit(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
		limit = min(max(v, 1), 1000)
	}
	entries, err := a.cfg.Store.AuditLog(r.Context(), limit)
	if err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	type entry struct {
		At     time.Time       `json:"at"`
		User   string          `json:"user"`
		Action string          `json:"action"`
		Detail json.RawMessage `json:"detail"`
		IP     string          `json:"ip"`
	}
	out := []entry{}
	for _, e := range entries {
		out = append(out, entry{At: e.At, User: e.User, Action: e.Action, Detail: json.RawMessage(e.Detail), IP: e.IP})
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"entries": out})
}

// record writes an audit entry for an admin action.
func (a *API) record(r *http.Request, action string, detail any) {
	id := auth.FromContext(r.Context())
	var uid int64
	if id != nil {
		uid = id.User.ID
	}
	if err := a.cfg.Store.Audit(r.Context(), uid, action, realip.FromContext(r.Context()).String(), detail, time.Now()); err != nil {
		a.cfg.Log.Error("audit", "err", err)
	}
	a.cfg.Hub.Publish("audit", map[string]string{"action": action})
}

// versionJSON is one installed version of a pack.
type versionJSON struct {
	Pack          string  `json:"pack"`
	Version       string  `json:"version"`
	File          string  `json:"file"`
	Name          string  `json:"name"`
	Title         string  `json:"title"`
	Language      string  `json:"language"`
	Flavour       string  `json:"flavour"`
	Date          string  `json:"date"`
	SizeBytes     int64   `json:"size_bytes"`
	ArticleCount  int64   `json:"article_count"`
	Latest        bool    `json:"latest"`
	Primary       bool    `json:"primary"` // the one users see
	Pinned        bool    `json:"pinned"`
	Configured    bool    `json:"configured"` // its pack is in the settings
	Index         string  `json:"index"`      // ready, building or missing
	IndexProgress float64 `json:"index_progress,omitempty"`

	Modified time.Time `json:"modified,omitzero"` // when the file last changed on disk
}

// status is the dashboard: updater, recent runs, disk, installed versions, users.
func (a *API) status(w http.ResponseWriter, r *http.Request) {
	runs, err := a.cfg.Store.Runs(r.Context(), 10)
	if err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	pins, err := a.cfg.Store.Pins(r.Context())
	if err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	users, err := a.cfg.Store.UserStats(r.Context())
	if err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	if runs == nil {
		runs = []store.Run{} // an empty list, not null, before the first run
	}
	out := map[string]any{"runs": runs, "users": users, "versions": a.versions(pins)}
	if a.cfg.Updater != nil {
		out["updater"] = a.cfg.Updater.Status()
	}
	space := map[string]uint64{}
	if free, err := disk.Free(a.cfg.DataDir); err == nil {
		space["free_bytes"] = free
		out["disk_free_bytes"] = free
	}
	if total, err := disk.Size(a.cfg.DataDir); err == nil {
		space["total_bytes"] = total
	}
	out["disk"] = space
	httpjson.Write(w, http.StatusOK, out)
}

func (a *API) versions(pins map[string]bool) []versionJSON {
	configured := map[[2]string]bool{}
	for _, p := range a.cfg.Settings.Get().Packs {
		configured[[2]string{p.Name, p.Flavour}] = true
	}
	var building string
	var progress float64
	if a.cfg.Indexes != nil {
		building, progress = a.cfg.Indexes.Building()
	}
	cat := a.cfg.Catalog()
	out := []versionJSON{}
	for _, z := range cat.ZIMs() {
		n := z.URLName()
		j := versionJSON{Pack: z.Pack(), Version: n, File: z.File(), Name: z.Name, Title: z.Title, Language: z.Language,
			Flavour: z.Flavour, Date: z.Date, SizeBytes: z.SizeBytes, ArticleCount: z.ArticleCount,
			Latest: cat.IsLatest(z), Primary: cat.IsPrimary(z), Pinned: pins[z.File()],
			Configured: configured[[2]string{z.Name, z.Flavour}], Index: "missing"}
		if fi, err := os.Stat(z.Path); err == nil {
			j.Modified = fi.ModTime()
		}
		switch {
		case building == n:
			j.Index, j.IndexProgress = "building", progress
		case a.cfg.Indexes != nil && a.cfg.Indexes.Get(n) != nil:
			j.Index = "ready"
		}
		out = append(out, j)
	}
	slices.SortStableFunc(out, func(x, y versionJSON) int {
		if c := cmp.Compare(x.Pack, y.Pack); c != 0 {
			return c
		}
		return cmp.Compare(y.Version, x.Version) // newest first
	})
	return out
}

// RunEvents publishes "progress" (updater and index builds, when they
// change) and "library" (versions installed or removed) until ctx ends. "run"
// is published by the updater's OnRunFinished callback instead, as a run can
// start and end between two polls. Clients refetch the status on "run", "library" and
// "reset".
func (a *API) RunEvents(ctx context.Context) {
	t := time.NewTicker(a.eventsEvery)
	defer t.Stop()
	var lastProgress string
	lastVersions := -1
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p := map[string]any{}
		if a.cfg.Updater != nil {
			p["updater"] = a.cfg.Updater.Status()
		}
		if a.cfg.Indexes != nil {
			b, f := a.cfg.Indexes.Building()
			p["index"] = map[string]any{"version": b, "progress": f}
		}
		if b, _ := json.Marshal(p); string(b) != lastProgress {
			lastProgress = string(b)
			a.cfg.Hub.Publish("progress", p)
		}
		if n := len(a.cfg.Catalog().ZIMs()); n != lastVersions {
			if lastVersions >= 0 {
				a.cfg.Hub.Publish("library", map[string]int{"versions": n})
			}
			lastVersions = n
		}
	}
}

func (a *API) getSettings(w http.ResponseWriter, _ *http.Request) {
	httpjson.Write(w, http.StatusOK, a.cfg.Settings.Get())
}

// putSettings merges a partial document over the current settings,
// validates, saves and applies it. The audit entry names the sections that
// changed, not their values (webhook URLs can hold tokens).
func (a *API) putSettings(w http.ResponseWriter, r *http.Request) {
	old := a.cfg.Settings.Get()
	next := a.cfg.Settings.Get() // a copy: decoding into it can't touch the live settings
	if err := httpjson.Decode(r, &next); err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	if err := a.cfg.Settings.Update(r.Context(), next); err != nil {
		httpjson.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.record(r, "settings.update", map[string][]string{"changed": changedSections(old, next)})
	httpjson.Write(w, http.StatusOK, next)
}

func changedSections(old, next settings.Settings) []string {
	var a, b map[string]json.RawMessage
	ob, _ := json.Marshal(old)
	nb, _ := json.Marshal(next)
	_ = json.Unmarshal(ob, &a)
	_ = json.Unmarshal(nb, &b)
	out := []string{}
	for k, v := range b {
		if string(a[k]) != string(v) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func (a *API) catalog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	start, _ := strconv.Atoi(q.Get("start"))
	count, _ := strconv.Atoi(q.Get("count"))
	if count == 0 {
		count = 50
	}
	page, err := opds.Browse(r.Context(), a.cfg.Client, a.cfg.Settings.Get().Catalog,
		opds.BrowseQuery{Query: q.Get("q"), Lang: q.Get("lang"), Category: q.Get("category"), Start: start, Count: count})
	if err != nil {
		a.upstream(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, page)
}

// catalogFacets lists the upstream languages and categories, cached for an hour.
func (a *API) catalogFacets(w http.ResponseWriter, r *http.Request) {
	catalog := a.cfg.Settings.Get().Catalog
	a.facetsMu.Lock()
	defer a.facetsMu.Unlock()
	if a.facets == nil || a.facetsOf != catalog || time.Since(a.facetsAt) > time.Hour {
		f, err := opds.CatalogFacets(r.Context(), a.cfg.Client, catalog)
		if err != nil {
			a.upstream(w, err)
			return
		}
		a.facets, a.facetsAt, a.facetsOf = &f, time.Now(), catalog
	}
	httpjson.Write(w, http.StatusOK, a.facets)
}

func (a *API) upstream(w http.ResponseWriter, err error) {
	a.cfg.Log.Warn("upstream catalog", "err", err)
	httpjson.WriteError(w, http.StatusBadGateway, "the Kiwix catalog couldn't be reached: "+err.Error())
}

func (a *API) update(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Updater == nil {
		httpjson.WriteError(w, http.StatusServiceUnavailable, "updater_unavailable")
		return
	}
	if err := a.cfg.Updater.Trigger("manual"); err != nil {
		httpjson.WriteError(w, http.StatusConflict, "busy")
		return
	}
	a.record(r, "update.run", map[string]any{})
	httpjson.Write(w, http.StatusAccepted, map[string]bool{"started": true})
}

// download pauses, resumes or cancels the current download.
func (a *API) download(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Updater == nil {
		httpjson.WriteError(w, http.StatusServiceUnavailable, "updater_unavailable")
		return
	}
	file, action := r.PathValue("file"), r.PathValue("action")
	var err error
	switch action {
	case "pause":
		err = a.cfg.Updater.Pause(file)
	case "resume":
		err = a.cfg.Updater.Resume(file)
	case "cancel":
		err = a.cfg.Updater.Cancel(file)
	default:
		httpjson.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	if errors.Is(err, updater.ErrNoDownload) {
		httpjson.WriteError(w, http.StatusConflict, "that file isn't downloading")
		return
	}
	if err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	a.record(r, "download."+action, map[string]string{"file": file})
	httpjson.Write(w, http.StatusOK, a.cfg.Updater.Status())
}

func (a *API) installed(file string) (kiwix.ZIM, bool) {
	for _, z := range a.cfg.Catalog().ZIMs() {
		if z.File() == file {
			return z, true
		}
	}
	return kiwix.ZIM{}, false
}

func (a *API) pin(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Updater == nil {
		httpjson.WriteError(w, http.StatusServiceUnavailable, "updater_unavailable")
		return
	}
	file := r.PathValue("file")
	pin := filepath.Base(r.URL.Path) == "pin"
	var err error
	if pin {
		err = a.cfg.Updater.Pin(r.Context(), file)
	} else {
		err = a.cfg.Updater.Unpin(r.Context(), file)
	}
	switch {
	case errors.Is(err, updater.ErrNotInstalled):
		httpjson.WriteError(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	action := "version.unpin"
	if pin {
		action = "version.pin"
	}
	a.record(r, action, map[string]string{"file": file})
	httpjson.Write(w, http.StatusOK, map[string]bool{"pinned": pin})
}

// scan looks for ZIM files added, replaced or deleted by hand.
func (a *API) scan(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Updater == nil {
		httpjson.WriteError(w, http.StatusServiceUnavailable, "updater_unavailable")
		return
	}
	// Many files on a slow disk can take longer than the usual deadline.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
	c, err := a.cfg.Updater.Scan(r.Context())
	names := func(paths []string) []string {
		out := []string{}
		for _, p := range paths {
			out = append(out, filepath.Base(p))
		}
		return out
	}
	added, replaced, removed := names(c.Added), names(c.Replaced), names(c.Removed)
	if c.Any() {
		a.record(r, "library.scan", map[string][]string{"added": added, "replaced": replaced, "removed": removed})
	}
	if errors.Is(err, updater.ErrLibraryBusy) {
		httpjson.WriteError(w, http.StatusConflict, "a pack is being installed or deleted; try again when it's done")
		return
	}
	if err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	type skipped struct {
		File   string `json:"file"`
		Reason string `json:"reason"`
	}
	skips := []skipped{}
	for _, s := range c.Skipped {
		skips = append(skips, skipped{filepath.Base(s.Path), s.Reason})
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"added": added, "replaced": replaced, "removed": removed, "skipped": skips})
}

func (a *API) deleteVersion(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Updater == nil {
		httpjson.WriteError(w, http.StatusServiceUnavailable, "updater_unavailable")
		return
	}
	file := r.PathValue("file")
	err := a.cfg.Updater.DeleteVersion(r.Context(), file)
	switch {
	case errors.Is(err, updater.ErrNotInstalled):
		httpjson.WriteError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, updater.ErrBusy):
		httpjson.WriteError(w, http.StatusConflict, "an update is running; try again when it's done")
	case errors.Is(err, updater.ErrNewest):
		httpjson.WriteError(w, http.StatusConflict, err.Error())
	case err != nil:
		httpjson.Fail(w, r, a.cfg.Log, err)
	default:
		a.record(r, "version.delete", map[string]string{"file": file})
		w.WriteHeader(http.StatusNoContent)
	}
}

// rebuildIndex queues a version's title index to be rebuilt in the background.
func (a *API) rebuildIndex(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Indexes == nil {
		httpjson.WriteError(w, http.StatusServiceUnavailable, "title indexes unavailable")
		return
	}
	file := r.PathValue("file")
	b, ok := a.installed(file)
	if !ok {
		httpjson.WriteError(w, http.StatusNotFound, "no such version installed")
		return
	}
	a.cfg.Indexes.Rebuild(b.Path)
	a.record(r, "index.rebuild", map[string]string{"file": file})
	httpjson.Write(w, http.StatusAccepted, map[string]bool{"started": true})
}

func (a *API) notifyTest(w http.ResponseWriter, r *http.Request) {
	results := a.cfg.Notifier.Test(r.Context())
	a.record(r, "notify.test", map[string]any{"channels": len(results)})
	httpjson.Write(w, http.StatusOK, map[string]any{"results": results})
}

func (a *API) logs(w http.ResponseWriter, r *http.Request) {
	level := slog.LevelInfo
	if v := r.URL.Query().Get("level"); v != "" {
		if err := level.UnmarshalText([]byte(v)); err != nil {
			httpjson.WriteError(w, http.StatusBadRequest, "level must be info, warn or error")
			return
		}
	}
	recs := []LogRecord{}
	if a.cfg.Logs != nil {
		recs = a.cfg.Logs.Records(level)
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"records": recs})
}

// whoami is GET /api/admin/whoami: identity, groups, and how the request
// reached the server, for checking TRUSTED_PROXIES and the groups claim.
func (a *API) whoami(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	forwarded := map[string]string{}
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "X-Real-Ip", "Forwarded"} {
		if v := r.Header.Values(h); len(v) > 0 {
			forwarded[h] = strings.Join(v, ", ")
		}
	}
	proxies := make([]string, 0, len(a.cfg.TrustedProxies))
	for _, p := range a.cfg.TrustedProxies {
		proxies = append(proxies, p.String())
	}
	httpjson.Write(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id": id.User.ID, "iss": id.User.Iss, "sub": id.User.Sub, "email": id.User.Email, "name": id.User.Name,
		},
		"groups":             id.Session.Groups,
		"admin_group":        a.cfg.AdminGroup,
		"is_admin":           id.IsAdmin,
		"session_created_at": id.Session.CreatedAt.Unix(),
		"client_ip":          realip.FromContext(r.Context()).String(),
		"peer":               r.RemoteAddr,
		"forwarded_headers":  forwarded,
		"trusted_proxies":    proxies,
	})
}

// revokeAll is POST /api/admin/sessions/revoke-all: sign out everyone,
// including the caller.
func (a *API) revokeAll(w http.ResponseWriter, r *http.Request) {
	n, err := a.cfg.Store.DeleteAllSessions(r.Context())
	if err != nil {
		httpjson.Fail(w, r, a.cfg.Log, err)
		return
	}
	a.record(r, "sessions.revoke_all", map[string]int64{"revoked": n})
	a.cfg.Log.Info("all sessions revoked", "by_user_id", auth.FromContext(r.Context()).User.ID, "count", n)
	httpjson.Write(w, http.StatusOK, map[string]any{"revoked": n})
}
