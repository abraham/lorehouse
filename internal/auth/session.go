// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"

	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/store"
)

// Identity is the signed-in user behind a request.
type Identity struct {
	User    store.User
	Session store.Session
	// IsAdmin means the groups from the latest sign-in include ADMIN_GROUP.
	IsAdmin bool
	// AdminFresh means IsAdmin and the provider's auth_time is under 12 h old.
	AdminFresh bool
}

type identityKey struct{}

// WithIdentity returns ctx carrying id, as the guards do for the handlers
// behind them. Tests use it to call those handlers directly.
func WithIdentity(ctx context.Context, id *Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// FromContext returns the identity attached by RequireUser or RequireAdmin.
func FromContext(ctx context.Context) *Identity {
	id, _ := ctx.Value(identityKey{}).(*Identity)
	return id
}

// identify loads the session behind the request's cookie, or nil when there
// is none or it has expired (absolute 30 days, idle 7 days).
func (a *Auth) identify(r *http.Request) (*Identity, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, nil
	}
	ctx, now := r.Context(), a.now()
	s, err := a.cfg.Store.Session(ctx, hashToken(c.Value))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !now.Before(s.ExpiresAt) || now.Sub(s.LastSeenAt) >= SessionIdleTTL {
		return nil, a.cfg.Store.DeleteSession(ctx, s.ID)
	}
	if now.Sub(s.LastSeenAt) >= touchEvery {
		if err := a.cfg.Store.TouchSession(ctx, s.ID, now); err != nil {
			return nil, err
		}
		s.LastSeenAt = now
	}
	u, err := a.cfg.Store.UserByID(ctx, s.UserID)
	if err != nil {
		return nil, err
	}
	admin := slices.Contains(s.Groups, a.cfg.AdminGroup)
	fresh := admin && s.AuthTimeKnown && now.Sub(s.AuthenticatedAt) < AdminFreshness && !s.AuthenticatedAt.After(now.Add(clockSkew))
	return &Identity{User: u, Session: s, IsAdmin: admin, AdminFresh: fresh}, nil
}

// originOK reports whether the request's Origin is exactly PUBLIC_URL's.
// Sandboxed ZIM pages send "Origin: null" and fail here.
func (a *Auth) originOK(r *http.Request) bool {
	return r.Header.Get("Origin") == a.origin
}

func csrfOK(r *http.Request, id *Identity) bool {
	t := r.Header.Get("X-CSRF-Token")
	return t != "" && subtle.ConstantTimeCompare([]byte(t), []byte(id.Session.CSRFToken)) == 1
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// RequireUser admits any signed-in user. api selects JSON errors (401/503)
// over page behaviour (redirect to sign-in).
func (a *Auth) RequireUser(next http.Handler, api bool) http.Handler {
	return a.guard(next, api, false)
}

// RequireAdmin additionally needs ADMIN_GROUP and a provider sign-in under 12 h old.
func (a *Auth) RequireAdmin(next http.Handler, api bool) http.Handler {
	return a.guard(next, api, true)
}

func (a *Auth) guard(next http.Handler, api, admin bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if api {
			w.Header().Set("Cache-Control", "private, no-store")
		}
		if !a.Enabled() {
			a.deny(w, r, api, http.StatusServiceUnavailable, "sign_in_not_configured", "Sign-in isn't configured on this server.")
			return
		}
		if !a.Available() {
			w.Header().Set("Retry-After", "30")
			a.deny(w, r, api, http.StatusServiceUnavailable, "sign_in_unavailable", "Sign-in is temporarily unavailable. Try again shortly.")
			return
		}
		id, err := a.identify(r)
		if err != nil {
			a.cfg.Log.Error("session lookup", "err", err)
			a.deny(w, r, api, http.StatusInternalServerError, "internal", "Something went wrong.")
			return
		}
		if id == nil {
			if _, err := r.Cookie(sessionCookie); err == nil {
				clearCookie(w, sessionCookie)
			}
			if api {
				httpjson.Write(w, http.StatusUnauthorized, map[string]any{"error": "unauthenticated", "login_url": "/auth/login"})
				return
			}
			http.Redirect(w, r, "/auth/login?rd="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		if admin && !id.IsAdmin {
			a.deny(w, r, api, http.StatusForbidden, "forbidden", "This page needs membership in the "+a.cfg.AdminGroup+" group.")
			return
		}
		if admin && !id.AdminFresh {
			rd := r.URL.RequestURI()
			if api {
				rd = "/settings"
			}
			login := "/auth/login?step_up=1&rd=" + url.QueryEscape(rd)
			if api {
				httpjson.Write(w, http.StatusUnauthorized, map[string]any{"error": "step_up_required", "step_up": true, "login_url": login})
				return
			}
			http.Redirect(w, r, login, http.StatusFound)
			return
		}
		if api && !safeMethod(r.Method) && (!a.originOK(r) || !csrfOK(r, id)) {
			httpjson.Write(w, http.StatusForbidden, map[string]any{"error": "csrf"})
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
	})
}

func (a *Auth) deny(w http.ResponseWriter, _ *http.Request, api bool, code int, errCode, msg string) {
	if api {
		httpjson.Write(w, code, map[string]any{"error": errCode})
		return
	}
	page(w, code, msg, "")
}

// page writes a minimal HTML message; retry, if set, links to a fresh sign-in.
func page(w http.ResponseWriter, code int, msg, retry string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	link := `<a href="/">Back to Lorehouse</a>`
	if retry != "" {
		link = fmt.Sprintf(`<a href="%s">Try again</a> · %s`, html.EscapeString(retry), link)
	}
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><title>Lorehouse</title><h1>%s</h1><p>%s</p><p>%s</p></html>`,
		html.EscapeString(http.StatusText(code)), html.EscapeString(msg), link)
}

// StillAllowed rechecks a long-lived request (the Settings event stream):
// whether its session still exists and, for admin, still belongs to an admin
// whose sign-in is fresh. It turns false after signing everyone out, a
// back-channel logout, or the step-up window passing.
func (a *Auth) StillAllowed(r *http.Request, admin bool) bool {
	id, err := a.identify(r)
	if err != nil || id == nil {
		return false
	}
	return !admin || (id.IsAdmin && id.AdminFresh)
}
