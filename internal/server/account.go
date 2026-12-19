// SPDX-License-Identifier: MIT

package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/realip"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
	"github.com/abraham/lorehouse/internal/updater"
)

// account serves the signed-in endpoints that exist so far: the profile
// (with the CSRF token the SPA sends on writes), session revocation, and the
// admin whoami debug view.
type account struct {
	store    *store.Store
	cfg      config.Config
	log      *slog.Logger
	updater  Updater
	settings *settings.Store
}

func unix(t time.Time) int64 { return t.Unix() }

// me is GET /api/me.
func (a *account) me(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                 id.User.ID,
		"email":              id.User.Email,
		"name":               id.User.Name,
		"is_admin":           id.IsAdmin,
		"admin_fresh":        id.AdminFresh,
		"history_paused":     id.User.HistoryPaused,
		"csrf_token":         id.Session.CSRFToken,
		"authenticated_at":   unix(id.Session.AuthenticatedAt),
		"session_expires_at": unix(id.Session.ExpiresAt),
	})
}

// revokeOthers is POST /api/me/sessions/revoke-others: sign out other devices.
func (a *account) revokeOthers(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	n, err := a.store.DeleteUserSessions(r.Context(), id.User.ID, id.Session.ID)
	if err != nil {
		a.log.Error("revoking sessions", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

// revokeAll is POST /api/admin/sessions/revoke-all: sign out everyone, including the caller.
func (a *account) revokeAll(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	n, err := a.store.DeleteAllSessions(r.Context())
	if err == nil {
		err = a.store.Audit(r.Context(), id.User.ID, "sessions.revoke_all", realip.FromContext(r.Context()).String(),
			map[string]int64{"revoked": n}, time.Now())
	}
	if err != nil {
		a.log.Error("revoking all sessions", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	a.log.Info("all sessions revoked", "by_user_id", id.User.ID, "count", n)
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

// whoami is GET /api/admin/whoami: identity, groups, and how the request
// reached the server, for checking TRUSTED_PROXIES and the groups claim.
func (a *account) whoami(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id": id.User.ID, "iss": id.User.Iss, "sub": id.User.Sub, "email": id.User.Email, "name": id.User.Name,
		},
		"groups":             id.Session.Groups,
		"admin_group":        a.cfg.AdminGroup,
		"is_admin":           id.IsAdmin,
		"admin_fresh":        id.AdminFresh,
		"authenticated_at":   unix(id.Session.AuthenticatedAt),
		"auth_time_known":    id.Session.AuthTimeKnown,
		"session_created_at": unix(id.Session.CreatedAt),
		"client_ip":          realip.FromContext(r.Context()).String(),
		"peer":               r.RemoteAddr,
		"forwarded_headers":  forwarded,
		"trusted_proxies":    proxies,
	})
}

// runUpdate is POST /api/admin/update: start an update run now.
func (a *account) runUpdate(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	if a.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "updater_unavailable"})
		return
	}
	if err := a.updater.Trigger("manual"); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "busy"})
		return
	}
	if err := a.store.Audit(r.Context(), id.User.ID, "update.run", realip.FromContext(r.Context()).String(), map[string]any{}, time.Now()); err != nil {
		a.log.Error("audit", "err", err)
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

// status is GET /api/admin/status: the updater's live state, recent runs and free space.
func (a *account) status(w http.ResponseWriter, r *http.Request) {
	runs, err := a.store.Runs(r.Context(), 10)
	if err != nil {
		a.log.Error("listing runs", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	out := map[string]any{"runs": runs}
	if a.updater != nil {
		out["updater"] = a.updater.Status()
	}
	if free, err := updater.FreeBytes(a.cfg.DataDir); err == nil {
		out["disk_free_bytes"] = free
	}
	writeJSON(w, http.StatusOK, out)
}

// getSettings is GET /api/admin/settings: the runtime settings document.
func (a *account) getSettings(w http.ResponseWriter, _ *http.Request) {
	if a.settings == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "settings_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, a.settings.Get())
}

// putSettings is PUT /api/admin/settings: replace the runtime settings. The
// audit entry lists the sections that changed, not their values (webhook
// URLs can hold tokens).
func (a *account) putSettings(w http.ResponseWriter, r *http.Request) {
	if a.settings == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "settings_unavailable"})
		return
	}
	old := a.settings.Get()
	next := old
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&next); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if err := a.settings.Update(r.Context(), next); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	id := auth.FromContext(r.Context())
	if err := a.store.Audit(r.Context(), id.User.ID, "settings.update", realip.FromContext(r.Context()).String(),
		map[string][]string{"changed": changedSections(old, next)}, time.Now()); err != nil {
		a.log.Error("audit", "err", err)
	}
	writeJSON(w, http.StatusOK, next)
}

// changedSections names the top-level settings keys whose values differ.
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
