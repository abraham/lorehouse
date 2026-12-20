// SPDX-License-Identifier: MIT

package server

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/realip"
	"github.com/abraham/lorehouse/internal/store"
)

// account serves the signed-in endpoints that exist so far: the profile
// (with the CSRF token the SPA sends on writes), session revocation, and the
// admin whoami debug view.
type account struct {
	store *store.Store
	cfg   config.Config
	log   *slog.Logger
}

func unix(t time.Time) int64 { return t.Unix() }

// me is GET /api/me.
func (a *account) me(w http.ResponseWriter, r *http.Request) {
	id := auth.FromContext(r.Context())
	httpjson.Write(w, http.StatusOK, map[string]any{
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
		httpjson.WriteError(w, http.StatusInternalServerError, "internal")
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"revoked": n})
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
		httpjson.WriteError(w, http.StatusInternalServerError, "internal")
		return
	}
	a.log.Info("all sessions revoked", "by_user_id", id.User.ID, "count", n)
	httpjson.Write(w, http.StatusOK, map[string]any{"revoked": n})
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
	httpjson.Write(w, http.StatusOK, map[string]any{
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
