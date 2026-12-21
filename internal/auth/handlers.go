// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/abraham/lorehouse/internal/httpjson"
	"github.com/abraham/lorehouse/internal/realip"
	"github.com/abraham/lorehouse/internal/store"
)

// Login starts sign-in: GET /auth/login?rd=<path>[&step_up=1].
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := a.provider()
	if p == nil {
		a.deny(w, r, false, http.StatusServiceUnavailable, "", unavailableMsg(a.Enabled()))
		return
	}
	if a.loginsInFlight(r) >= maxLoginsInFlight {
		page(w, http.StatusTooManyRequests, "Too many sign-ins are in progress in this browser. Finish or close them, or wait 10 minutes.", "")
		return
	}
	now := a.now()
	st := loginState{
		State:    randomToken(),
		Nonce:    randomToken(),
		Verifier: oauth2.GenerateVerifier(),
		Return:   safeReturn(r.URL.Query().Get("rd")),
		StepUp:   r.URL.Query().Get("step_up") == "1",
		Started:  now.Unix(),
		Expires:  now.Add(loginTTL).Unix(),
	}
	if err := a.setLoginCookie(w, st); err != nil {
		page(w, http.StatusInternalServerError, "Couldn't start sign-in.", "")
		return
	}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier)}
	if st.StepUp {
		// Ask the provider to authenticate again rather than reuse its SSO session.
		// Not max_age=0: Authelia 4.39 then rejects the consent even after a fresh
		// password entry. The callback's auth_time check enforces freshness anyway.
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"))
	}
	http.Redirect(w, r, p.oauth.AuthCodeURL(st.State, opts...), http.StatusFound)
}

func unavailableMsg(enabled bool) string {
	if !enabled {
		return "Sign-in isn't configured on this server."
	}
	return "Sign-in is temporarily unavailable because the identity provider can't be reached. Try again shortly."
}

// Callback finishes sign-in: GET /auth/callback?code=&state=.
func (a *Auth) Callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := a.provider()
	if p == nil {
		a.deny(w, r, false, http.StatusServiceUnavailable, "", unavailableMsg(a.Enabled()))
		return
	}
	q := r.URL.Query()
	st, ok := a.readLoginState(r, q.Get("state"))
	if !ok {
		page(w, http.StatusBadRequest, "This sign-in link has expired or was already used.", "/auth/login")
		return
	}
	clearCookie(w, loginCookieName(st.State))
	retry := "/auth/login?rd=" + url.QueryEscape(st.Return)
	if st.StepUp {
		retry += "&step_up=1"
	}
	if e := q.Get("error"); e != "" {
		a.cfg.Log.Info("provider refused sign-in", "error", e, "description", q.Get("error_description"))
		page(w, http.StatusForbidden, "The identity provider didn't complete sign-in ("+e+").", retry)
		return
	}
	ctx := oidc.ClientContext(r.Context(), a.client)
	in, fail := a.verify(ctx, p, q.Get("code"), st)
	if fail == nil {
		fail = a.checkStepUp(st, in)
	}
	var userID int64
	if fail == nil {
		userID, fail = a.startSession(ctx, w, r, in)
	}
	if fail != nil {
		page(w, fail.status, fail.msg, retry)
		return
	}
	a.cfg.Log.Info("signed in", "user_id", userID, "admin", slices.Contains(in.claims.groups, a.cfg.AdminGroup),
		"step_up", st.StepUp, "ip", realip.FromContext(r.Context()).String())
	http.Redirect(w, r, st.Return, http.StatusSeeOther)
}

// signIn is what a verified callback says about the user.
type signIn struct {
	issuer, subject string
	claims          claims
	idToken         string    // raw, for id_token_hint on logout
	authTime        time.Time // the provider's auth_time, when known
	authTimeKnown   bool
}

// failure is the error page a sign-in step ends with.
type failure struct {
	status int
	msg    string
}

var errBadToken = &failure{http.StatusBadRequest, "The identity provider returned an invalid sign-in token."}

// verify exchanges the code, checks the ID token and its nonce, and merges
// the ID token's claims with UserInfo's.
func (a *Auth) verify(ctx context.Context, p *provider, code string, st loginState) (signIn, *failure) {
	tok, err := p.oauth.Exchange(ctx, code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		a.cfg.Log.Warn("code exchange failed", "err", err)
		return signIn{}, &failure{http.StatusBadGateway, "Couldn't complete sign-in with the identity provider."}
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.verifier.Verify(ctx, raw)
	if err != nil {
		a.cfg.Log.Warn("ID token rejected", "err", err)
		return signIn{}, errBadToken
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(st.Nonce)) != 1 {
		a.cfg.Log.Warn("ID token nonce mismatch")
		return signIn{}, errBadToken
	}
	idc := map[string]any{}
	if err := idt.Claims(&idc); err != nil {
		return signIn{}, errBadToken
	}
	// Authelia often releases groups only through UserInfo, so merge both.
	uic := map[string]any{}
	if ui, err := p.op.UserInfo(ctx, oauth2.StaticTokenSource(tok)); err != nil {
		a.cfg.Log.Warn("userinfo request failed; using ID token claims only", "err", err)
	} else if ui.Subject != idt.Subject {
		a.cfg.Log.Warn("userinfo subject doesn't match the ID token; ignoring it")
	} else if err := ui.Claims(&uic); err != nil {
		a.cfg.Log.Warn("userinfo claims unreadable", "err", err)
	}
	c := mergeClaims(idc, uic, a.cfg.GroupsClaim)
	// Back-channel logout tokens carry the ID token's sid, so never take it from UserInfo.
	c.sid, _ = idc["sid"].(string)
	authTime, known := unixClaim(idc, "auth_time")
	return signIn{issuer: idt.Issuer, subject: idt.Subject, claims: c, idToken: raw, authTime: authTime, authTimeKnown: known}, nil
}

// checkStepUp rejects an admin step-up that the provider answered with an
// earlier sign-in instead of a fresh one.
func (a *Auth) checkStepUp(st loginState, in signIn) *failure {
	if st.StepUp && (!in.authTimeKnown || in.authTime.Before(time.Unix(st.Started, 0).Add(-clockSkew))) {
		a.cfg.Log.Warn("step-up rejected: provider reused an earlier sign-in", "auth_time_known", in.authTimeKnown)
		return &failure{http.StatusForbidden, "Admin access needs a fresh sign-in, but the identity provider reused an earlier one. " +
			"Sign out of the identity provider and try again. The provider must honour prompt=login and include auth_time in the ID token."}
	}
	return nil
}

// startSession saves the user and a new session, replacing the browser's
// previous one, and sets the session cookie.
func (a *Auth) startSession(ctx context.Context, w http.ResponseWriter, r *http.Request, in signIn) (int64, *failure) {
	now := a.now()
	u, err := a.cfg.Store.UpsertUser(ctx, in.issuer, in.subject, in.claims.email, in.claims.name, now)
	if err != nil {
		a.cfg.Log.Error("saving user", "err", err)
		return 0, &failure{http.StatusInternalServerError, "Couldn't save the sign-in."}
	}
	// Never reuse a session across sign-ins. If the old one can't be deleted,
	// this browser still moves to the new one; the old one expires on its own.
	if old, err := r.Cookie(sessionCookie); err == nil {
		if err := a.cfg.Store.DeleteSession(ctx, hashToken(old.Value)); err != nil {
			a.cfg.Log.Warn("deleting the previous session at sign-in", "err", err)
		}
	}
	authAt := now
	if in.authTimeKnown {
		authAt = in.authTime
	}
	token := randomToken()
	err = a.cfg.Store.CreateSession(ctx, store.Session{
		ID: hashToken(token), UserID: u.ID,
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(SessionAbsoluteTTL),
		AuthenticatedAt: authAt, AuthTimeKnown: in.authTimeKnown,
		Groups: in.claims.groups, CSRFToken: randomToken(), IDToken: in.idToken, SID: in.claims.sid,
	})
	if err != nil {
		a.cfg.Log.Error("saving session", "err", err)
		return 0, &failure{http.StatusInternalServerError, "Couldn't save the sign-in."}
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", MaxAge: int(SessionAbsoluteTTL.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	return u.ID, nil
}

// Logout ends the session: POST /auth/logout with the same Origin and
// X-CSRF-Token checks as other writes. It answers {"redirect": URL}, the
// provider's end-session endpoint when it has one.
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.originOK(r) {
		httpjson.Write(w, http.StatusForbidden, map[string]any{"error": "csrf"})
		return
	}
	redirect := "/"
	if a.Enabled() {
		id, err := a.identify(r)
		if err != nil {
			httpjson.Write(w, http.StatusInternalServerError, map[string]any{"error": "internal"})
			return
		}
		if id != nil {
			if !csrfOK(r, id) {
				httpjson.Write(w, http.StatusForbidden, map[string]any{"error": "csrf"})
				return
			}
			if err := a.cfg.Store.DeleteSession(r.Context(), id.Session.ID); err != nil {
				httpjson.Write(w, http.StatusInternalServerError, map[string]any{"error": "internal"})
				return
			}
			if p := a.provider(); p != nil && p.endSession != "" {
				if u, err := url.Parse(p.endSession); err == nil {
					q := u.Query()
					q.Set("client_id", a.cfg.ClientID)
					q.Set("post_logout_redirect_uri", a.cfg.PublicURL.String()+"/")
					if id.Session.IDToken != "" {
						q.Set("id_token_hint", id.Session.IDToken)
					}
					u.RawQuery = q.Encode()
					redirect = u.String()
				}
			}
		}
	}
	clearCookie(w, sessionCookie)
	httpjson.Write(w, http.StatusOK, map[string]any{"redirect": redirect})
}

const backchannelEvent = "http://schemas.openid.net/event/backchannel-logout"

// Backchannel implements OpenID Connect Back-Channel Logout 1.0:
// POST /auth/backchannel-logout with a signed logout_token. It is only
// active when the provider advertises backchannel_logout_supported.
func (a *Auth) Backchannel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := a.provider()
	if p == nil || !p.backchannel {
		httpjson.Write(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	raw := r.PostFormValue("logout_token")
	if raw == "" {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	ctx := oidc.ClientContext(r.Context(), a.client)
	// Logout tokens need not carry exp, so expiry is checked by hand below.
	lt, err := p.op.Verifier(&oidc.Config{ClientID: a.cfg.ClientID, SkipExpiryCheck: true, Now: a.cfg.Now}).Verify(ctx, raw)
	if err != nil {
		a.cfg.Log.Warn("back-channel logout token rejected", "err", err)
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	var c struct {
		Events map[string]json.RawMessage `json:"events"`
		Nonce  *json.RawMessage           `json:"nonce"`
		SID    string                     `json:"sid"`
		JTI    string                     `json:"jti"`
		Exp    *int64                     `json:"exp"`
	}
	now := a.now()
	if err := lt.Claims(&c); err != nil || c.Events == nil || c.Events[backchannelEvent] == nil || c.Nonce != nil ||
		(lt.Subject == "" && c.SID == "") || lt.IssuedAt.IsZero() || lt.IssuedAt.After(now.Add(clockSkew)) ||
		now.Sub(lt.IssuedAt) > logoutMaxAge+clockSkew || !logoutType(raw) ||
		(c.Exp != nil && !now.Before(time.Unix(*c.Exp, 0).Add(clockSkew))) {
		a.cfg.Log.Warn("back-channel logout token has invalid claims")
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	jti := lt.Issuer + "\x00" + c.JTI
	if c.JTI != "" && a.logoutSeen(jti, now) {
		a.cfg.Log.Warn("back-channel logout token replayed")
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	var n int64
	if c.SID != "" {
		n, err = a.cfg.Store.DeleteSessionsBySID(r.Context(), lt.Issuer, c.SID)
	} else {
		n, err = a.cfg.Store.DeleteSessionsBySubject(r.Context(), lt.Issuer, lt.Subject)
	}
	if err != nil {
		httpjson.Write(w, http.StatusInternalServerError, map[string]any{"error": "internal"})
		return
	}
	if c.JTI != "" {
		a.logoutUsed(jti, lt.IssuedAt.Add(logoutMaxAge+2*clockSkew), now)
	}
	a.cfg.Log.Info("back-channel logout", "sessions", n)
	w.WriteHeader(http.StatusOK)
}

// logoutType reports whether the token's JOSE typ header, if any, is one a
// logout token may have: logout+jwt (as the spec recommends) or plain JWT.
// Other typed JWTs, such as at+jwt access tokens, are refused.
func logoutType(raw string) bool {
	h, _, _ := strings.Cut(raw, ".")
	b, err := base64.RawURLEncoding.DecodeString(h)
	if err != nil {
		return false
	}
	var hdr struct {
		Typ string `json:"typ"`
	}
	if json.Unmarshal(b, &hdr) != nil {
		return false
	}
	switch strings.TrimPrefix(strings.ToLower(hdr.Typ), "application/") {
	case "", "jwt", "logout+jwt":
		return true
	}
	return false
}

// logoutSeen reports whether a logout token with this issuer and jti was
// already used. Tokens older than logoutMaxAge are refused anyway, so
// entries are dropped once they pass that age.
func (a *Auth) logoutSeen(key string, now time.Time) bool {
	a.jtiMu.Lock()
	defer a.jtiMu.Unlock()
	for k, until := range a.jtis {
		if now.After(until) {
			delete(a.jtis, k)
		}
	}
	_, ok := a.jtis[key]
	return ok
}

func (a *Auth) logoutUsed(key string, until, now time.Time) {
	a.jtiMu.Lock()
	defer a.jtiMu.Unlock()
	if a.jtis == nil {
		a.jtis = map[string]time.Time{}
	}
	if until.After(now) {
		a.jtis[key] = until
	}
}

type claims struct {
	email, name, sid string
	groups           []string
}

// mergeClaims prefers ID token values, fills gaps from UserInfo, and unions groups from both.
func mergeClaims(idc, uic map[string]any, groupsClaim string) claims {
	str := func(k string) string {
		for _, m := range []map[string]any{idc, uic} {
			if v, ok := m[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	c := claims{email: str("email"), name: str("name")}
	if c.name == "" {
		c.name = str("preferred_username")
	}
	for _, m := range []map[string]any{idc, uic} {
		switch v := m[groupsClaim].(type) {
		case string:
			c.groups = append(c.groups, v)
		case []any:
			for _, g := range v {
				if s, ok := g.(string); ok {
					c.groups = append(c.groups, s)
				}
			}
		}
	}
	slices.Sort(c.groups)
	c.groups = slices.Compact(c.groups)
	if c.groups == nil {
		c.groups = []string{}
	}
	return c
}

func unixClaim(m map[string]any, k string) (time.Time, bool) {
	if v, ok := m[k].(float64); ok && v > 0 {
		return time.Unix(int64(v), 0), true
	}
	return time.Time{}, false
}
