// SPDX-License-Identifier: MIT

// Package authtest is an in-process fake OIDC provider for tests: discovery,
// JWKS, token (with PKCE and client_secret_basic), UserInfo, and signed
// back-channel logout tokens. Tests decide what each sign-in returns.
package authtest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	ClientID     = "lorehouse"
	ClientSecret = "test-secret"
	keyID        = "test-key"
)

// Grant describes what the provider returns for one sign-in.
type Grant struct {
	Sub, Email, Name string
	Groups           []string
	// GroupsInUserInfoOnly leaves groups out of the ID token, as Authelia often does.
	GroupsInUserInfoOnly bool
	// AuthTime is the auth_time claim; zero omits it.
	AuthTime time.Time
	SID      string
	// Overrides for negative tests.
	Audience     string        // default ClientID
	Nonce        string        // default: the nonce from the authorization request
	ExpiresIn    time.Duration // default 5 minutes; negative issues an expired token
	UserInfoSub  string        // default Sub
	UserInfoSID  string        // a sid claim in UserInfo only
	SignWithKey  *rsa.PrivateKey
	OmitIDToken  bool
	ErrorOnToken bool
}

// Request is what the client sent to the authorization endpoint.
type Request struct {
	ClientID, RedirectURI, State, Nonce, Scope string
	CodeChallenge, CodeChallengeMethod         string
	Prompt, MaxAge                             string
}

type issued struct {
	grant     Grant
	req       Request
	challenge string
}

type Provider struct {
	*httptest.Server
	Key *rsa.PrivateKey
	Now func() time.Time
	// Backchannel and EndSession control what discovery advertises.
	Backchannel bool
	EndSession  bool

	users map[string]Grant // Serve's sign-in page

	mu     sync.Mutex
	codes  map[string]issued
	tokens map[string]Grant
	last   Request
}

func New(t testing.TB) *Provider {
	t.Helper()
	p, err := newProvider()
	if err != nil {
		t.Fatal(err)
	}
	p.Start()
	t.Cleanup(p.Close)
	return p
}

func newProvider() (*Provider, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	p := &Provider{Key: key, Now: time.Now, Backchannel: true, EndSession: true,
		codes: map[string]issued{}, tokens: map[string]Grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /userinfo", p.userinfo)
	mux.HandleFunc("GET /authorize", p.signInPage)
	mux.HandleFunc("GET /authorize/approve", p.approve)
	mux.HandleFunc("GET /logout", p.logout)
	p.Server = httptest.NewUnstartedServer(mux)
	return p, nil
}

// Serve runs the provider as a standalone server for browser tests: it
// listens on addr and calls itself issuer (which may differ from addr when a
// port is published). Users sign in by choosing one of users on a page.
func Serve(ctx context.Context, addr, issuer string, users map[string]Grant) (*Provider, error) {
	p, err := newProvider()
	if err != nil {
		return nil, err
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	p.Listener = l
	p.users = users
	p.Start()
	p.URL = strings.TrimSuffix(issuer, "/")
	return p, nil
}

// signInPage lists the users to sign in as, each a link that approves the
// authorization request.
func (p *Provider) signInPage(w http.ResponseWriter, r *http.Request) {
	names := make([]string, 0, len(p.users))
	for n := range p.users {
		names = append(names, n)
	}
	slices.Sort(names)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprint(w, `<!doctype html><title>Fake sign-in</title><h1>Fake OIDC provider</h1><ul>`)
	for _, n := range names {
		q := r.URL.Query()
		q.Set("user", n)
		_, _ = fmt.Fprintf(w, `<li><a href="/authorize/approve?%s">Sign in as %s</a>`, html.EscapeString(q.Encode()), html.EscapeString(n))
	}
	_, _ = fmt.Fprint(w, `</ul>`)
}

func (p *Provider) approve(w http.ResponseWriter, r *http.Request) {
	g, ok := p.users[r.URL.Query().Get("user")]
	if !ok {
		http.Error(w, "unknown user", http.StatusBadRequest)
		return
	}
	g.AuthTime = p.Now()
	g.SID = token()
	cb, err := p.authorize(r.URL, g)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, cb, http.StatusFound)
}

func (p *Provider) logout(w http.ResponseWriter, r *http.Request) {
	if to := r.URL.Query().Get("post_logout_redirect_uri"); to != "" {
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	_, _ = fmt.Fprint(w, "signed out")
}

func (p *Provider) Issuer() string { return p.URL }

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	m := map[string]any{
		"issuer":                                p.URL,
		"authorization_endpoint":                p.URL + "/authorize",
		"token_endpoint":                        p.URL + "/token",
		"userinfo_endpoint":                     p.URL + "/userinfo",
		"jwks_uri":                              p.URL + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"backchannel_logout_supported":          p.Backchannel,
	}
	if p.EndSession {
		m["end_session_endpoint"] = p.URL + "/logout"
	}
	writeJSON(w, m)
}

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.Key.PublicKey, KeyID: keyID, Algorithm: "RS256", Use: "sig"}}})
}

// Authorize plays the user approving the authorization request at authURL
// and returns the callback URL the browser would be sent to.
func (p *Provider) Authorize(t testing.TB, authURL string, g Grant) string {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	cb, err := p.authorize(u, g)
	if err != nil {
		t.Fatalf("%v: %s", err, authURL)
	}
	return cb
}

func (p *Provider) authorize(u *url.URL, g Grant) (string, error) {
	q := u.Query()
	req := Request{
		ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"), State: q.Get("state"), Nonce: q.Get("nonce"),
		Scope: q.Get("scope"), CodeChallenge: q.Get("code_challenge"), CodeChallengeMethod: q.Get("code_challenge_method"),
		Prompt: q.Get("prompt"), MaxAge: q.Get("max_age"),
	}
	if q.Get("response_type") != "code" || req.ClientID != ClientID || req.CodeChallengeMethod != "S256" || req.CodeChallenge == "" {
		return "", errors.New("bad authorization request")
	}
	code := token()
	p.mu.Lock()
	p.codes[code] = issued{grant: g, req: req, challenge: req.CodeChallenge}
	p.last = req
	p.mu.Unlock()
	cb, _ := url.Parse(req.RedirectURI)
	cq := cb.Query()
	cq.Set("code", code)
	cq.Set("state", req.State)
	cb.RawQuery = cq.Encode()
	return cb.String(), nil
}

// LastRequest returns the most recent authorization request.
func (p *Provider) LastRequest() Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	if !ok || id != ClientID || secret != ClientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	if err := r.ParseForm(); err != nil || r.PostForm.Get("grant_type") != "authorization_code" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	is, ok := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code")) // single use
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || is.grant.ErrorOnToken || r.PostForm.Get("redirect_uri") != is.req.RedirectURI ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != is.challenge {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	g, now := is.grant, p.Now()
	claims := map[string]any{
		"iss": p.URL, "sub": g.Sub, "aud": ClientID, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"nonce": is.req.Nonce, "email": g.Email, "name": g.Name,
	}
	if g.Audience != "" {
		claims["aud"] = g.Audience
	}
	if g.Nonce != "" {
		claims["nonce"] = g.Nonce
	}
	if g.ExpiresIn != 0 {
		claims["exp"] = now.Add(g.ExpiresIn).Unix()
	}
	if !g.AuthTime.IsZero() {
		claims["auth_time"] = g.AuthTime.Unix()
	}
	if g.SID != "" {
		claims["sid"] = g.SID
	}
	if g.Groups != nil && !g.GroupsInUserInfoOnly {
		claims["groups"] = g.Groups
	}
	access := token()
	p.mu.Lock()
	p.tokens[access] = g
	p.mu.Unlock()
	resp := map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 300}
	if !g.OmitIDToken {
		resp["id_token"] = p.sign(g.SignWithKey, claims)
	}
	writeJSON(w, resp)
}

func (p *Provider) userinfo(w http.ResponseWriter, r *http.Request) {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	p.mu.Lock()
	g, ok := p.tokens[h[min(len(h), len(prefix)):]]
	p.mu.Unlock()
	if len(h) <= len(prefix) || !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	sub := g.Sub
	if g.UserInfoSub != "" {
		sub = g.UserInfoSub
	}
	m := map[string]any{"sub": sub, "email": g.Email, "name": g.Name}
	if g.UserInfoSID != "" {
		m["sid"] = g.UserInfoSID
	}
	if g.Groups != nil {
		m["groups"] = g.Groups
	}
	writeJSON(w, m)
}

// LogoutToken signs a back-channel logout token. Claims override the
// defaults (iss, aud, iat, jti and the logout event); a nil value removes a claim.
func (p *Provider) LogoutToken(key *rsa.PrivateKey, claims map[string]any) string {
	return p.TypedLogoutToken("JWT", claims, key)
}

// TypedLogoutToken is LogoutToken with the JOSE typ header set to typ.
func (p *Provider) TypedLogoutToken(typ string, claims map[string]any, key *rsa.PrivateKey) string {
	c := map[string]any{
		"iss": p.URL, "aud": ClientID, "iat": p.Now().Unix(), "jti": token(),
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	}
	for k, v := range claims {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return p.signTyped(key, jose.ContentType(typ), c)
}

func (p *Provider) sign(key *rsa.PrivateKey, claims map[string]any) string {
	return p.signTyped(key, "JWT", claims)
}

func (p *Provider) signTyped(key *rsa.PrivateKey, typ jose.ContentType, claims map[string]any) string {
	if key == nil {
		key = p.Key
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: keyID}},
		(&jose.SignerOptions{}).WithType(typ))
	if err != nil {
		panic(err)
	}
	out, err := jwt.Signed(s).Claims(claims).Serialize()
	if err != nil {
		panic(err)
	}
	return out
}

// Unsigned returns an alg=none JWT, which a verifier must reject.
func Unsigned(claims map[string]any) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	b, _ := json.Marshal(claims)
	return h + "." + base64.RawURLEncoding.EncodeToString(b) + "."
}

func token() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
