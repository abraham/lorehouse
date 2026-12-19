// SPDX-License-Identifier: MIT

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// loginState is everything the callback needs, kept in a short-lived signed
// cookie per sign-in attempt, so two tabs signing in at once don't collide.
type loginState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
	StepUp   bool   `json:"u,omitempty"`
	Started  int64  `json:"t"` // Unix seconds
	Expires  int64  `json:"e"`
}

func loginCookieName(state string) string {
	if len(state) > 16 {
		state = state[:16]
	}
	return loginCookiePrefx + state
}

// sign binds the cookie name into the MAC, so a value can't be replayed under another name.
func (a *Auth) sign(name string, payload []byte) string {
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(a.mac(name, payload))
}

func (a *Auth) mac(name string, payload []byte) []byte {
	m := hmac.New(sha256.New, a.key)
	m.Write([]byte(name))
	m.Write([]byte{0})
	m.Write(payload)
	return m.Sum(nil)
}

func (a *Auth) unsign(name, value string) ([]byte, bool) {
	p, s, ok := strings.Cut(value, ".")
	if !ok {
		return nil, false
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(p)
	sig, err2 := base64.RawURLEncoding.DecodeString(s)
	if err1 != nil || err2 != nil || !hmac.Equal(sig, a.mac(name, payload)) {
		return nil, false
	}
	return payload, true
}

func (a *Auth) setLoginCookie(w http.ResponseWriter, st loginState) error {
	payload, err := json.Marshal(st)
	if err != nil {
		return err
	}
	name := loginCookieName(st.State)
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: a.sign(name, payload), Path: "/", MaxAge: int(loginTTL.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// readLoginState returns the unexpired login state whose cookie matches state.
func (a *Auth) readLoginState(r *http.Request, state string) (loginState, bool) {
	var st loginState
	if state == "" {
		return st, false
	}
	c, err := r.Cookie(loginCookieName(state))
	if err != nil {
		return st, false
	}
	payload, ok := a.unsign(c.Name, c.Value)
	if !ok || json.Unmarshal(payload, &st) != nil {
		return st, false
	}
	if a.now().Unix() >= st.Expires || subtle.ConstantTimeCompare([]byte(st.State), []byte(state)) != 1 {
		return st, false
	}
	return st, true
}

// loginsInFlight counts valid, unexpired login cookies on the request.
func (a *Auth) loginsInFlight(r *http.Request) int {
	n := 0
	for _, c := range r.Cookies() {
		if !strings.HasPrefix(c.Name, loginCookiePrefx) {
			continue
		}
		var st loginState
		if payload, ok := a.unsign(c.Name, c.Value); ok && json.Unmarshal(payload, &st) == nil && a.now().Unix() < st.Expires {
			n++
		}
	}
	return n
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// safeReturn accepts only same-site relative paths, so sign-in can't be
// turned into an open redirect.
func safeReturn(rd string) string {
	if rd == "" || !strings.HasPrefix(rd, "/") || strings.HasPrefix(rd, "//") || strings.HasPrefix(rd, "/\\") ||
		strings.ContainsAny(rd, "\\\r\n\t") || strings.HasPrefix(rd, "/auth/") {
		return "/"
	}
	u, err := url.Parse(rd)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	return rd
}

// ClearSession expires the session cookie, after the session itself is gone
// (for example when a user deletes their account).
func ClearSession(w http.ResponseWriter) { clearCookie(w, sessionCookie) }
