// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/abraham/lorehouse/internal/admin"
	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/auth/authtest"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/me"
	"github.com/abraham/lorehouse/internal/metrics"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
	"github.com/abraham/lorehouse/internal/updater"
)

const publicURL = "https://lorehouse.example.com"

func testUI() fstest.MapFS {
	return fstest.MapFS{"index.html": {Data: []byte("<title>Lorehouse</title>")}}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type fakeUpdater struct {
	mu       sync.Mutex
	triggers []string
	busy     bool
	calls    []string // pause, resume, cancel, delete and pin calls: "action file"
	errs     map[string]error
	db       *store.Store // where pins go, as the real updater's do
}

func (f *fakeUpdater) act(action, file string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[action+" "+file]; err != nil {
		return err
	}
	f.calls = append(f.calls, action+" "+file)
	return nil
}

func (f *fakeUpdater) Pause(file string) error  { return f.act("pause", file) }
func (f *fakeUpdater) Resume(file string) error { return f.act("resume", file) }
func (f *fakeUpdater) Cancel(file string) error { return f.act("cancel", file) }
func (f *fakeUpdater) DeleteVersion(_ context.Context, file string) error {
	return f.act("delete", file)
}

func (f *fakeUpdater) Pin(ctx context.Context, file string) error {
	if err := f.act("pin", file); err != nil {
		return err
	}
	return f.db.Pin(ctx, file, time.Now())
}

func (f *fakeUpdater) Unpin(ctx context.Context, file string) error {
	if err := f.act("unpin", file); err != nil {
		return err
	}
	return f.db.Unpin(ctx, file)
}

func (f *fakeUpdater) Trigger(trigger string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.busy {
		return updater.ErrBusy
	}
	f.triggers = append(f.triggers, trigger)
	f.busy = true
	return nil
}

func (f *fakeUpdater) Status() updater.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return updater.Status{Running: f.busy, PackStatus: updater.PackStatus{Pack: "p (maxi)"}}
}

type env struct {
	settings *settings.Runtime
	hub      *admin.Hub
	logs     *admin.LogBuffer
	lib      *library
	upd      *fakeUpdater
	t        *testing.T
	h        http.Handler
	idp      *authtest.Provider
	db       *store.Store
	clock    *clock
	kiwix    int

	authDone chan struct{} // closed when auth.Run returns
	stopAuth func()
}

type envOpt func(*authtest.Provider)

// newEnv wires the real router, auth and store to a fake OIDC provider.
func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	e := &env{t: t, idp: authtest.New(t), clock: &clock{t: time.Unix(1_900_000_000, 0)}, upd: &fakeUpdater{}}
	e.idp.Now = e.clock.Now
	for _, o := range opts {
		o(e.idp)
	}
	vars := map[string]string{
		"PUBLIC_URL": publicURL, "TRUSTED_PROXIES": "172.18.0.0/16",
		"OIDC_ISSUER_URL": e.idp.Issuer(), "OIDC_CLIENT_ID": authtest.ClientID, "OIDC_CLIENT_SECRET": authtest.ClientSecret,
		"AUTH_RATE": "100000", // every test request shares one IP
		"DATA_DIR":  t.TempDir(),
	}
	cfg, err := config.Load(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	e.db, err = store.Open(t.Context(), filepath.Join(t.TempDir(), "lorehouse.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.db.Close() })
	e.upd.db = e.db
	log := slog.New(slog.DiscardHandler)
	a, err := auth.New(t.Context(), auth.Config{
		PublicURL: cfg.PublicURL, Issuer: cfg.OIDCIssuer, ClientID: cfg.OIDCClientID, ClientSecret: cfg.OIDCClientSecret,
		GroupsClaim: cfg.OIDCGroupsClaim, AdminGroup: cfg.AdminGroup, Store: e.db, Log: log,
		HTTPClient: e.idp.Client(), Now: e.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	e.authDone, e.stopAuth = make(chan struct{}), cancel
	go func() { a.Run(ctx); close(e.authDone) }()
	t.Cleanup(func() { cancel(); <-e.authDone }) // before the database closes
	deadline := time.Now().Add(5 * time.Second)
	for !a.Available() {
		if time.Now().After(deadline) {
			t.Fatal("provider not discovered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cat := testLibrary(t)
	e.settings, err = settings.Load(t.Context(), e.db, filepath.Join(t.TempDir(), "none.yaml"), log)
	if err != nil {
		t.Fatal(err)
	}
	e.lib, e.hub = cat, admin.NewHub()
	e.logs = admin.NewLogBuffer(e.hub)
	e.h = New(Options{
		Config: cfg, Log: log, Metrics: metrics.New(), Auth: a, Ready: func() bool { return true },
		UI: testUI(),
		Admin: admin.New(admin.Config{Store: e.db, Settings: e.settings, Updater: e.upd, Catalog: func() *kiwix.Catalog { return cat.catalog },
			Indexes: cat, Logs: e.logs, Hub: e.hub, DataDir: cfg.DataDir, Log: log,
			TrustedProxies: cfg.TrustedProxies, AdminGroup: cfg.AdminGroup,
			Allowed: func(r *http.Request) bool { return a.StillAllowed(r, true) }}),
		Me: me.New(me.Config{Store: e.db, Catalog: func() *kiwix.Catalog { return cat.catalog }, Indexes: cat, Log: log, Now: e.clock.Now}),
		Kiwix: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			e.kiwix++
			_, _ = io.WriteString(w, "kiwix")
		}),
	})
	return e
}

// browser keeps cookies (ignoring Secure, as tests run over plain HTTP).
type browser struct {
	e   *env
	jar map[string]string
}

func (e *env) browser() *browser { return &browser{e: e, jar: map[string]string{}} }

type resp struct {
	*httptest.ResponseRecorder
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %s", r.Code, r.Body.String())
	}
	return m
}

// do sends a request; hdr is name/value pairs, where "RemoteAddr" sets the
// peer and "Body" a JSON body.
func (b *browser) do(method, target string, hdr ...string) resp {
	var body io.Reader
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Body" {
			body = strings.NewReader(hdr[i+1])
		}
	}
	req := httptest.NewRequestWithContext(b.e.t.Context(), method, target, body)
	req.RemoteAddr = "203.0.113.5:4000"
	for name, v := range b.jar {
		req.AddCookie(&http.Cookie{Name: name, Value: v})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		switch hdr[i] {
		case "RemoteAddr":
			req.RemoteAddr = hdr[i+1]
		case "Body":
			req.Header.Set("Content-Type", "application/json")
		default:
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	rec := httptest.NewRecorder()
	b.e.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.jar, c.Name)
		} else {
			b.jar[c.Name] = c.Value
		}
	}
	return resp{rec}
}

// startLogin follows /auth/login and returns the provider authorization URL.
func (b *browser) startLogin(query string) string {
	b.e.t.Helper()
	r := b.do("GET", "/auth/login"+query)
	if r.Code != http.StatusFound || !strings.HasPrefix(r.Header().Get("Location"), b.e.idp.Issuer()+"/authorize?") {
		b.e.t.Fatalf("login start = %d %q", r.Code, r.Header().Get("Location"))
	}
	return r.Header().Get("Location")
}

// finish sends the browser back to Lorehouse with the provider's answer.
func (b *browser) finish(callback string) resp {
	b.e.t.Helper()
	u, err := url.Parse(callback)
	if err != nil {
		b.e.t.Fatal(err)
	}
	if got := u.Scheme + "://" + u.Host + u.Path; got != publicURL+"/auth/callback" {
		b.e.t.Fatalf("redirect_uri = %s", got)
	}
	return b.do("GET", u.RequestURI())
}

func (b *browser) login(g authtest.Grant, query string) resp {
	b.e.t.Helper()
	return b.finish(b.e.idp.Authorize(b.e.t, b.startLogin(query), g))
}

func (b *browser) csrf() string {
	b.e.t.Helper()
	r := b.do("GET", "/api/me")
	if r.Code != 200 {
		b.e.t.Fatalf("GET /api/me = %d", r.Code)
	}
	return r.json(b.e.t)["csrf_token"].(string)
}

func (b *browser) write(method, target string) resp {
	return b.do(method, target, "Origin", publicURL, "X-CSRF-Token", b.csrf())
}

// send is a write with a JSON body.
func (b *browser) send(method, target, body string) resp {
	return b.do(method, target, "Origin", publicURL, "X-CSRF-Token", b.csrf(), "Body", body)
}

func (e *env) user(t *testing.T) authtest.Grant {
	return authtest.Grant{Sub: "user-1", Email: "user@example.com", Name: "Ursula", AuthTime: e.clock.Now(), SID: "sid-user"}
}

func (e *env) admin(t *testing.T) authtest.Grant {
	return authtest.Grant{Sub: "admin-1", Email: "admin@example.com", Name: "Ada", Groups: []string{"admins", "family"},
		AuthTime: e.clock.Now(), SID: "sid-admin"}
}

func signedIn(t *testing.T, r resp, wantReturn string) {
	t.Helper()
	if r.Code != http.StatusSeeOther || r.Header().Get("Location") != wantReturn {
		t.Fatalf("callback = %d Location=%q body=%s", r.Code, r.Header().Get("Location"), r.Body.String())
	}
}

func TestLoginFlowUser(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	r := b.do("GET", "/me/bookmarks?x=1")
	if r.Code != http.StatusFound || r.Header().Get("Location") != "/auth/login?rd=%2Fme%2Fbookmarks%3Fx%3D1" {
		t.Fatalf("anonymous /me = %d %q", r.Code, r.Header().Get("Location"))
	}
	signedIn(t, b.login(e.user(t), "?rd=/me/bookmarks?x=1"), "/me/bookmarks?x=1")

	req := e.idp.LastRequest()
	if !strings.Contains(req.Scope, "groups") || req.CodeChallengeMethod != "S256" || req.Prompt != "" || req.MaxAge != "" {
		t.Errorf("authorization request = %+v", req)
	}
	for name := range b.jar {
		if strings.HasPrefix(name, "__Host-lorehouse_auth_") {
			t.Errorf("login cookie %s not cleared", name)
		}
	}
	if _, ok := b.jar["__Host-lorehouse_session"]; !ok {
		t.Fatal("no session cookie")
	}
	if r := b.do("GET", "/me"); r.Code != 200 {
		t.Errorf("/me = %d", r.Code)
	}
	r = b.do("GET", "/api/me")
	me := r.json(t)
	if r.Code != 200 || me["email"] != "user@example.com" || me["is_admin"] != false || me["csrf_token"] == "" ||
		r.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("/api/me = %d %v %v", r.Code, me, r.Header())
	}
	if r := b.do("GET", "/settings"); r.Code != http.StatusForbidden {
		t.Errorf("non-admin /settings = %d", r.Code)
	}
	if r := b.do("GET", "/api/admin/whoami"); r.Code != http.StatusForbidden || r.json(t)["error"] != "forbidden" {
		t.Errorf("non-admin whoami = %d", r.Code)
	}
}

func TestAdminAndWhoami(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	signedIn(t, b.login(e.admin(t), "?rd=/settings"), "/settings")
	if r := b.do("GET", "/settings/packs"); r.Code != 200 {
		t.Errorf("admin /settings = %d", r.Code)
	}
	r := b.do("GET", "/api/admin/whoami", "RemoteAddr", "172.18.0.2:5000", "X-Forwarded-For", "6.6.6.6, 198.51.100.9", "X-Forwarded-Proto", "https")
	w := r.json(t)
	if r.Code != 200 || w["client_ip"] != "198.51.100.9" || w["is_admin"] != true || w["admin_fresh"] != true {
		t.Fatalf("whoami = %d %v", r.Code, w)
	}
	fwd := w["forwarded_headers"].(map[string]any)
	if fwd["X-Forwarded-For"] != "6.6.6.6, 198.51.100.9" || fwd["X-Forwarded-Proto"] != "https" {
		t.Errorf("forwarded headers = %v", fwd)
	}
	if g := w["groups"].([]any); len(g) != 2 || g[0] != "admins" {
		t.Errorf("groups = %v", g)
	}
}

func TestGroupsClaimSources(t *testing.T) {
	e := newEnv(t)
	for name, tc := range map[string]struct {
		g     authtest.Grant
		admin bool
	}{
		"userinfo only": {authtest.Grant{Sub: "a", Groups: []string{"admins"}, GroupsInUserInfoOnly: true, AuthTime: e.clock.Now()}, true},
		"no groups":     {authtest.Grant{Sub: "b", AuthTime: e.clock.Now()}, false},
		"other group":   {authtest.Grant{Sub: "c", Groups: []string{"family"}, AuthTime: e.clock.Now()}, false},
		// A userinfo response for another subject is ignored, so its groups don't count.
		"userinfo for another subject": {authtest.Grant{Sub: "d", Groups: []string{"admins"}, GroupsInUserInfoOnly: true,
			UserInfoSub: "someone-else", AuthTime: e.clock.Now()}, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := e.browser()
			signedIn(t, b.login(tc.g, ""), "/")
			if got := b.do("GET", "/api/me").json(t)["is_admin"]; got != tc.admin {
				t.Errorf("is_admin = %v, want %v", got, tc.admin)
			}
		})
	}
}

func TestCallbackRejects(t *testing.T) {
	e := newEnv(t)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ok := e.user(t)
	with := func(f func(*authtest.Grant)) authtest.Grant { g := ok; f(&g); return g }
	for name, tc := range map[string]struct {
		g      authtest.Grant
		mangle func(callback string) string
		code   int
	}{
		"wrong nonce":    {g: with(func(g *authtest.Grant) { g.Nonce = "other" }), code: 400},
		"wrong audience": {g: with(func(g *authtest.Grant) { g.Audience = "someone-else" }), code: 400},
		"expired token":  {g: with(func(g *authtest.Grant) { g.ExpiresIn = -time.Minute }), code: 400},
		"wrong key":      {g: with(func(g *authtest.Grant) { g.SignWithKey = otherKey }), code: 400},
		"no id token":    {g: with(func(g *authtest.Grant) { g.OmitIDToken = true }), code: 400},
		"token error":    {g: with(func(g *authtest.Grant) { g.ErrorOnToken = true }), code: 502},
		"bad state": {g: ok, code: 400, mangle: func(cb string) string {
			return strings.Replace(cb, "state=", "state=x", 1)
		}},
		"provider error": {g: ok, code: 403, mangle: func(cb string) string {
			u, _ := url.Parse(cb)
			q := u.Query()
			q.Del("code")
			q.Set("error", "access_denied")
			u.RawQuery = q.Encode()
			return u.String()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			b := e.browser()
			cb := e.idp.Authorize(t, b.startLogin(""), tc.g)
			if tc.mangle != nil {
				cb = tc.mangle(cb)
			}
			r := b.finish(cb)
			if r.Code != tc.code {
				t.Errorf("callback = %d, want %d: %s", r.Code, tc.code, r.Body.String())
			}
			if _, ok := b.jar["__Host-lorehouse_session"]; ok {
				t.Error("session created on a rejected callback")
			}
		})
	}

	t.Run("missing login cookie", func(t *testing.T) {
		b := e.browser()
		cb := e.idp.Authorize(t, b.startLogin(""), ok)
		b.jar = map[string]string{}
		if r := b.finish(cb); r.Code != 400 {
			t.Errorf("callback without its cookie = %d", r.Code)
		}
	})
	t.Run("replayed callback", func(t *testing.T) {
		b := e.browser()
		cb := e.idp.Authorize(t, b.startLogin(""), ok)
		signedIn(t, b.finish(cb), "/")
		if r := b.finish(cb); r.Code != 400 {
			t.Errorf("second use of a callback = %d", r.Code)
		}
	})
	t.Run("expired login", func(t *testing.T) {
		b := e.browser()
		cb := e.idp.Authorize(t, b.startLogin(""), ok)
		e.clock.Add(11 * time.Minute)
		defer e.clock.Add(-11 * time.Minute)
		if r := b.finish(cb); r.Code != 400 {
			t.Errorf("callback after 11 minutes = %d", r.Code)
		}
	})
}

func TestOpenRedirectGuard(t *testing.T) {
	e := newEnv(t)
	for rd, want := range map[string]string{
		"/wiki/a?b=c":                  "/wiki/a?b=c",
		"//evil.example":               "/",
		"https://evil.example/":        "/",
		"/\\evil.example":              "/",
		"evil.example":                 "/",
		"javascript:alert(1)":          "/",
		"/auth/login":                  "/",
		"%2F%2Fevil.example":           "/",
		"/ok%0d%0aSet-Cookie:%20x%3Dy": "/ok%0d%0aSet-Cookie:%20x%3Dy",
	} {
		b := e.browser()
		signedIn(t, b.login(e.user(t), "?rd="+url.QueryEscape(rd)), want)
	}
}

func TestParallelLoginsAndLimit(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	first := e.idp.Authorize(t, b.startLogin("?rd=/a"), e.user(t))
	second := e.idp.Authorize(t, b.startLogin("?rd=/b"), e.user(t))
	signedIn(t, b.finish(second), "/b")
	signedIn(t, b.finish(first), "/a")

	c := e.browser()
	for range 5 {
		c.startLogin("")
	}
	if r := c.do("GET", "/auth/login"); r.Code != http.StatusTooManyRequests {
		t.Errorf("sixth login in flight = %d, want 429", r.Code)
	}
	e.clock.Add(11 * time.Minute) // the five expire
	c.startLogin("")
}

func TestStepUp(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	signedIn(t, b.login(e.admin(t), ""), "/")
	e.clock.Add(13 * time.Hour)

	r := b.do("GET", "/settings/packs")
	if r.Code != http.StatusFound || r.Header().Get("Location") != "/auth/login?step_up=1&rd=%2Fsettings%2Fpacks" {
		t.Fatalf("stale admin /settings = %d %q", r.Code, r.Header().Get("Location"))
	}
	r = b.do("GET", "/api/admin/whoami")
	if m := r.json(t); r.Code != 401 || m["error"] != "step_up_required" || m["step_up"] != true {
		t.Errorf("stale admin API = %d %v", r.Code, m)
	}
	if r := b.do("GET", "/api/me"); r.Code != 200 {
		t.Errorf("stale admin keeps user access, got %d", r.Code)
	}

	// The provider silently reuses its SSO session: auth_time is old.
	stale := e.admin(t)
	stale.AuthTime = e.clock.Now().Add(-13 * time.Hour)
	if r := b.login(stale, "?step_up=1&rd=/settings"); r.Code != http.StatusForbidden {
		t.Errorf("step-up with old auth_time = %d", r.Code)
	}
	if req := e.idp.LastRequest(); req.Prompt != "login" || req.MaxAge != "" {
		t.Errorf("step-up request prompt=%q max_age=%q", req.Prompt, req.MaxAge)
	}
	none := e.admin(t)
	none.AuthTime = time.Time{}
	if r := b.login(none, "?step_up=1&rd=/settings"); r.Code != http.StatusForbidden {
		t.Errorf("step-up without auth_time = %d", r.Code)
	}
	signedIn(t, b.login(e.admin(t), "?step_up=1&rd=/settings"), "/settings")
	if r := b.do("GET", "/settings"); r.Code != 200 {
		t.Errorf("after step-up /settings = %d", r.Code)
	}
}

func TestAdminClockFollowsAuthTime(t *testing.T) {
	e := newEnv(t)
	old := e.admin(t)
	old.AuthTime = e.clock.Now().Add(-13 * time.Hour) // a silent SSO re-login
	b := e.browser()
	signedIn(t, b.login(old, ""), "/")
	if r := b.do("GET", "/settings"); r.Code != http.StatusFound || !strings.Contains(r.Header().Get("Location"), "step_up=1") {
		t.Errorf("new session with old auth_time /settings = %d %q", r.Code, r.Header().Get("Location"))
	}

	missing := e.admin(t)
	missing.AuthTime = time.Time{}
	c := e.browser()
	signedIn(t, c.login(missing, ""), "/")
	if r := c.do("GET", "/api/me"); r.Code != 200 || r.json(t)["admin_fresh"] != false {
		t.Errorf("no auth_time: user access %d, admin must be stale", r.Code)
	}
	if r := c.do("GET", "/settings"); r.Code != http.StatusFound {
		t.Errorf("no auth_time /settings = %d", r.Code)
	}
}

func TestLogout(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	signedIn(t, b.login(e.user(t), ""), "/")
	csrf := b.csrf()

	if r := b.do("GET", "/auth/logout"); r.Code != http.StatusMethodNotAllowed || r.Header().Get("Allow") != "POST" {
		t.Errorf("GET /auth/logout = %d Allow=%q", r.Code, r.Header().Get("Allow"))
	}
	for name, hdr := range map[string][]string{
		"no token":     {"Origin", publicURL},
		"wrong token":  {"Origin", publicURL, "X-CSRF-Token", "nope"},
		"null origin":  {"Origin", "null", "X-CSRF-Token", csrf},
		"other origin": {"Origin", "https://evil.example", "X-CSRF-Token", csrf},
		"no origin":    {"X-CSRF-Token", csrf},
	} {
		if r := b.do("POST", "/auth/logout", hdr...); r.Code != http.StatusForbidden {
			t.Errorf("logout with %s = %d", name, r.Code)
		}
	}
	if r := b.do("GET", "/api/me"); r.Code != 200 {
		t.Fatal("rejected logouts must not end the session")
	}

	r := b.do("POST", "/auth/logout", "Origin", publicURL, "X-CSRF-Token", csrf)
	redirect, _ := url.Parse(r.json(t)["redirect"].(string))
	q := redirect.Query()
	if r.Code != 200 || redirect.Path != "/logout" || q.Get("id_token_hint") == "" || q.Get("client_id") != authtest.ClientID ||
		q.Get("post_logout_redirect_uri") != publicURL+"/" {
		t.Errorf("logout = %d %s", r.Code, redirect)
	}
	if r := b.do("GET", "/api/me"); r.Code != 401 {
		t.Errorf("after logout /api/me = %d", r.Code)
	}
}

func TestLogoutWithoutEndSession(t *testing.T) {
	e := newEnv(t, func(p *authtest.Provider) { p.EndSession = false })
	b := e.browser()
	signedIn(t, b.login(e.user(t), ""), "/")
	if r := b.write("POST", "/auth/logout"); r.Code != 200 || r.json(t)["redirect"] != "/" {
		t.Errorf("logout = %d %s", r.Code, r.Body.String())
	}
}

func TestCSRFOnWrites(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	signedIn(t, b.login(e.user(t), ""), "/")
	csrf := b.csrf()
	for name, hdr := range map[string][]string{
		"no token":    {"Origin", publicURL},
		"null origin": {"Origin", "null", "X-CSRF-Token", csrf},
		"no origin":   {"X-CSRF-Token", csrf},
	} {
		if r := b.do("POST", "/api/me/sessions/revoke-others", hdr...); r.Code != 403 || r.json(t)["error"] != "csrf" {
			t.Errorf("%s = %d", name, r.Code)
		}
	}
	if r := b.write("POST", "/api/me/sessions/revoke-others"); r.Code != 200 {
		t.Errorf("valid write = %d", r.Code)
	}
}

func TestRevokeSessions(t *testing.T) {
	e := newEnv(t)
	laptop, phone := e.browser(), e.browser()
	signedIn(t, laptop.login(e.user(t), ""), "/")
	signedIn(t, phone.login(e.user(t), ""), "/")
	if r := laptop.write("POST", "/api/me/sessions/revoke-others"); r.Code != 200 || r.json(t)["revoked"] != 1.0 {
		t.Fatalf("revoke-others = %d %s", r.Code, r.Body.String())
	}
	if laptop.do("GET", "/api/me").Code != 200 || phone.do("GET", "/api/me").Code != 401 {
		t.Error("revoke-others must keep this session and end the others")
	}

	admin := e.browser()
	signedIn(t, admin.login(e.admin(t), ""), "/")
	if r := admin.write("POST", "/api/admin/sessions/revoke-all"); r.Code != 200 || r.json(t)["revoked"] != 2.0 {
		t.Fatalf("revoke-all = %d %s", r.Code, r.Body.String())
	}
	if laptop.do("GET", "/api/me").Code != 401 || admin.do("GET", "/api/me").Code != 401 {
		t.Error("revoke-all must end every session, including the admin's")
	}
	log, _ := e.db.AuditLog(t.Context(), 10)
	if len(log) != 1 || log[0].Action != "sessions.revoke_all" || log[0].Detail != `{"revoked":2}` {
		t.Errorf("audit = %+v", log)
	}
}

func TestSessionLifetime(t *testing.T) {
	e := newEnv(t)
	idle := e.browser()
	signedIn(t, idle.login(e.user(t), ""), "/")
	busy := e.browser()
	signedIn(t, busy.login(e.user(t), ""), "/")

	for day := 1; day <= 29; day++ {
		e.clock.Add(24 * time.Hour)
		if r := busy.do("GET", "/api/me"); r.Code != 200 {
			t.Fatalf("day %d: active session ended early (%d)", day, r.Code)
		}
		if day == 7 {
			if r := idle.do("GET", "/api/me"); r.Code != 401 {
				t.Errorf("after 7 idle days = %d, want 401", r.Code)
			}
			if _, ok := idle.jar["__Host-lorehouse_session"]; ok {
				t.Error("expired session cookie not cleared")
			}
		}
	}
	e.clock.Add(24 * time.Hour)
	if r := busy.do("GET", "/api/me"); r.Code != 401 {
		t.Errorf("after 30 days = %d, want 401 (absolute lifetime)", r.Code)
	}
}

func TestSessionRotatesOnSignIn(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	signedIn(t, b.login(e.user(t), ""), "/")
	first := b.jar["__Host-lorehouse_session"]
	signedIn(t, b.login(e.user(t), ""), "/")
	if b.jar["__Host-lorehouse_session"] == first {
		t.Error("session ID reused across sign-ins")
	}
	if n, _ := e.db.CountSessions(t.Context()); n != 1 {
		t.Errorf("sessions = %d, the old one must be deleted", n)
	}
}

func TestBackchannelLogout(t *testing.T) {
	e := newEnv(t)
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	post := func(token string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/backchannel-logout", strings.NewReader(url.Values{"logout_token": {token}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec.Code
	}
	a, a2, u := e.browser(), e.browser(), e.browser()
	signedIn(t, a.login(e.admin(t), ""), "/")
	second := e.admin(t)
	second.SID = "sid-admin-2"
	signedIn(t, a2.login(second, ""), "/")
	signedIn(t, u.login(e.user(t), ""), "/")

	for name, tok := range map[string]string{
		"unsigned":         authtest.Unsigned(map[string]any{"iss": e.idp.Issuer(), "aud": authtest.ClientID, "sub": "admin-1", "iat": e.clock.Now().Unix()}),
		"wrong key":        e.idp.LogoutToken(otherKey, map[string]any{"sid": "sid-admin"}),
		"wrong audience":   e.idp.LogoutToken(nil, map[string]any{"sid": "sid-admin", "aud": "other"}),
		"has nonce":        e.idp.LogoutToken(nil, map[string]any{"sid": "sid-admin", "nonce": "n"}),
		"no event":         e.idp.LogoutToken(nil, map[string]any{"sid": "sid-admin", "events": nil}),
		"no sub or sid":    e.idp.LogoutToken(nil, nil),
		"expired":          e.idp.LogoutToken(nil, map[string]any{"sid": "sid-admin", "exp": e.clock.Now().Add(-time.Hour).Unix()}),
		"issued in future": e.idp.LogoutToken(nil, map[string]any{"sid": "sid-admin", "iat": e.clock.Now().Add(time.Hour).Unix()}),
		"issued long ago":  e.idp.LogoutToken(nil, map[string]any{"sid": "sid-admin", "iat": e.clock.Now().Add(-time.Hour).Unix()}),
		"access token typ": e.idp.TypedLogoutToken("at+jwt", map[string]any{"sid": "sid-admin"}, nil),
	} {
		if code := post(tok); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if a.do("GET", "/api/me").Code != 200 {
		t.Fatal("rejected tokens must not end sessions")
	}

	sidToken := e.idp.TypedLogoutToken("logout+jwt", map[string]any{"sid": "sid-admin"}, nil)
	if code := post(sidToken); code != 200 {
		t.Fatalf("valid sid token = %d", code)
	}
	if a.do("GET", "/api/me").Code != 401 || a2.do("GET", "/api/me").Code != 200 {
		t.Error("a sid logout ends only that provider session")
	}
	if code := post(sidToken); code != 400 {
		t.Errorf("replayed token (same jti) = %d, want 400", code)
	}
	if code := post(e.idp.LogoutToken(nil, map[string]any{"sub": "admin-1"})); code != 200 {
		t.Fatalf("valid sub token = %d", code)
	}
	if a2.do("GET", "/api/me").Code != 401 || u.do("GET", "/api/me").Code != 200 {
		t.Error("a sub logout ends all of that user's sessions and nobody else's")
	}
}

func TestSIDComesOnlyFromIDToken(t *testing.T) {
	e := newEnv(t)
	g := e.user(t)
	g.SID, g.UserInfoSID = "", "userinfo-sid"
	b := e.browser()
	signedIn(t, b.login(g, ""), "/")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/backchannel-logout",
		strings.NewReader(url.Values{"logout_token": {e.idp.LogoutToken(nil, map[string]any{"sid": "userinfo-sid"})}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.h.ServeHTTP(httptest.NewRecorder(), req)
	if b.do("GET", "/api/me").Code != 200 {
		t.Error("a sid seen only in UserInfo must not be matched by back-channel logout")
	}
}

func TestBackchannelNotAdvertised(t *testing.T) {
	e := newEnv(t, func(p *authtest.Provider) { p.Backchannel = false })
	b := e.browser()
	if r := b.do("POST", "/auth/backchannel-logout"); r.Code != 404 {
		t.Errorf("back-channel logout without provider support = %d", r.Code)
	}
}

// Run keeps expiring sessions after discovery, and returns when its context
// ends, so shutdown can wait for it before closing the database.
func TestAuthRunLastsUntilItsContextEnds(t *testing.T) {
	e := newEnv(t)
	select {
	case <-e.authDone:
		t.Fatal("Run returned while its context was live")
	case <-time.After(50 * time.Millisecond):
	}
	e.stopAuth()
	select {
	case <-e.authDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return after its context ended")
	}
}

func TestProviderUnavailable(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	issuer := down.URL
	down.Close()
	vars := map[string]string{"PUBLIC_URL": publicURL, "TRUSTED_PROXIES": "10.0.0.0/8",
		"OIDC_ISSUER_URL": issuer, "OIDC_CLIENT_ID": "x", "OIDC_CLIENT_SECRET": "y"}
	cfg, err := config.Load(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	db, _ := store.Open(t.Context(), filepath.Join(t.TempDir(), "db"))
	defer func() { _ = db.Close() }()
	log := slog.New(slog.DiscardHandler)
	a, _ := auth.New(t.Context(), auth.Config{PublicURL: cfg.PublicURL, Issuer: issuer, ClientID: "x", ClientSecret: "y", Store: db, Log: log})
	go a.Run(t.Context())
	h := New(Options{Config: cfg, Log: log, Auth: a, Ready: func() bool { return true },
		UI: testUI(), Kiwix: http.NotFoundHandler()})
	for target, want := range map[string]int{"/": 200, "/auth/login": 503, "/api/me": 503, "/me": 503, "/settings": 503, "/api/admin/whoami": 503} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", target, rec.Code, want)
		}
	}
}

// TestRouteSplit checks every route for anonymous, user, admin and stale-admin
// requests, with GET and with a CSRF-valid POST.
func TestRouteSplit(t *testing.T) {
	e := newEnv(t)
	anon, usr, adm, stale := e.browser(), e.browser(), e.browser(), e.browser()
	signedIn(t, usr.login(e.user(t), ""), "/")
	old := e.admin(t)
	old.AuthTime = e.clock.Now().Add(-13 * time.Hour)
	old.Sub = "admin-2"
	signedIn(t, stale.login(old, ""), "/")
	signedIn(t, adm.login(e.admin(t), ""), "/")
	who := []*browser{anon, usr, adm, stale}
	names := []string{"anonymous", "user", "admin", "stale admin"}

	login := "/auth/login?rd="
	stepUp := "/auth/login?step_up=1&rd="
	type want struct {
		code     int
		location string // prefix
	}
	w := func(code int) want { return want{code: code} }
	redirect := func(prefix string) want { return want{http.StatusFound, prefix} }
	for _, tc := range []struct {
		method, target string
		want           [4]want
	}{
		{"GET", "/", [4]want{w(200), w(200), w(200), w(200)}},
		{"POST", "/", [4]want{w(405), w(405), w(405), w(405)}},
		{"GET", "/search?q=x", [4]want{w(200), w(200), w(200), w(200)}},
		{"GET", "/wiki/collection/A", [4]want{w(200), w(200), w(200), w(200)}},
		{"GET", "/wiki/collection", [4]want{w(200), w(200), w(200), w(200)}},
		{"GET", "/collections", [4]want{w(200), w(200), w(200), w(200)}},
		{"GET", "/developers", [4]want{w(200), w(200), w(200), w(200)}},
		{"GET", "/random", [4]want{w(404), w(404), w(404), w(404)}},
		{"GET", "/me", [4]want{redirect(login), w(200), w(200), w(200)}},
		{"GET", "/me/history", [4]want{redirect(login), w(200), w(200), w(200)}},
		{"POST", "/me", [4]want{redirect(login), w(405), w(405), w(405)}},
		{"GET", "/settings", [4]want{redirect(login), w(403), w(200), redirect(stepUp)}},
		{"GET", "/settings/packs", [4]want{redirect(login), w(403), w(200), redirect(stepUp)}},
		{"POST", "/settings", [4]want{redirect(login), w(403), w(405), redirect(stepUp)}},
		{"GET", "/api/me", [4]want{w(401), w(200), w(200), w(200)}},
		{"POST", "/api/me", [4]want{w(401), w(405), w(405), w(405)}},
		{"GET", "/api/me/nope", [4]want{w(401), w(404), w(404), w(404)}},
		{"GET", "/api/me/bookmarks", [4]want{w(401), w(200), w(200), w(200)}},
		{"POST", "/api/me/history", [4]want{w(401), w(400), w(400), w(400)}},
		{"PUT", "/api/me/preferences", [4]want{w(401), w(403), w(403), w(403)}}, // no CSRF token
		{"GET", "/api/me/sessions/revoke-others", [4]want{w(401), w(405), w(405), w(405)}},
		{"GET", "/api/admin/whoami", [4]want{w(401), w(403), w(200), w(401)}},
		{"POST", "/api/admin/whoami", [4]want{w(401), w(403), w(405), w(401)}},
		{"GET", "/api/admin/sessions/revoke-all", [4]want{w(401), w(403), w(405), w(401)}},
		{"GET", "/api/admin/nope", [4]want{w(401), w(403), w(404), w(401)}},
		{"GET", "/api/admin/status", [4]want{w(401), w(403), w(200), w(401)}},
		{"GET", "/api/admin/update", [4]want{w(401), w(403), w(405), w(401)}},
		{"GET", "/api/admin/settings", [4]want{w(401), w(403), w(200), w(401)}},
		{"POST", "/api/admin/settings", [4]want{w(401), w(403), w(405), w(401)}},
		{"GET", "/api/v1/collections", [4]want{w(404), w(404), w(404), w(404)}},
		{"GET", "/auth/login", [4]want{redirect(e.idp.Issuer()), redirect(e.idp.Issuer()), redirect(e.idp.Issuer()), redirect(e.idp.Issuer())}},
		{"POST", "/auth/login", [4]want{w(405), w(405), w(405), w(405)}},
		{"GET", "/auth/logout", [4]want{w(405), w(405), w(405), w(405)}},
		{"GET", "/auth/callback", [4]want{w(400), w(400), w(400), w(400)}},
		{"GET", "/auth/nope", [4]want{w(404), w(404), w(404), w(404)}},
		{"GET", "/kiwix/catalog/v2/root.xml", [4]want{w(200), w(200), w(200), w(200)}},
		{"GET", "/healthz", [4]want{w(200), w(200), w(200), w(200)}},
	} {
		for i, b := range who {
			hdr := []string{}
			if tc.method == "POST" && b != anon {
				hdr = []string{"Origin", publicURL, "X-CSRF-Token", b.csrf()}
			}
			r := b.do(tc.method, tc.target, hdr...)
			exp := tc.want[i]
			if r.Code != exp.code || !strings.HasPrefix(r.Header().Get("Location"), exp.location) {
				t.Errorf("%s %s as %s = %d %q, want %d %q", tc.method, tc.target, names[i], r.Code, r.Header().Get("Location"), exp.code, exp.location)
			}
			if strings.HasPrefix(tc.target, "/api/me") || strings.HasPrefix(tc.target, "/api/admin") {
				if cc := r.Header().Get("Cache-Control"); cc != "private, no-store" {
					t.Errorf("%s %s as %s: Cache-Control %q", tc.method, tc.target, names[i], cc)
				}
			}
		}
	}

	// Public responses don't vary by session.
	for _, target := range []string{"/", "/wiki/collection/A", "/healthz", "/kiwix/catalog/v2/root.xml"} {
		a, b := anon.do("GET", target), adm.do("GET", target)
		a.Header().Del("Date")
		b.Header().Del("Date")
		if a.Body.String() != b.Body.String() || len(a.Result().Cookies())+len(b.Result().Cookies()) != 0 ||
			a.Header().Get("Cache-Control") != b.Header().Get("Cache-Control") || a.Header().Get("ETag") != b.Header().Get("ETag") {
			t.Errorf("%s differs between anonymous and signed-in requests", target)
		}
	}
}

func TestAdminUpdateEndpoints(t *testing.T) {
	e := newEnv(t)
	admin, user := e.browser(), e.browser()
	signedIn(t, admin.login(e.admin(t), ""), "/")
	signedIn(t, user.login(e.user(t), ""), "/")
	if r := user.write("POST", "/api/admin/update"); r.Code != 403 {
		t.Errorf("user starting an update = %d", r.Code)
	}
	if r := admin.do("POST", "/api/admin/update", "Origin", publicURL); r.Code != 403 {
		t.Errorf("update without CSRF token = %d", r.Code)
	}
	if r := admin.write("POST", "/api/admin/update"); r.Code != 202 || r.json(t)["started"] != true {
		t.Fatalf("update = %d %s", r.Code, r.Body.String())
	}
	if r := admin.write("POST", "/api/admin/update"); r.Code != 409 || r.json(t)["error"] != "busy" {
		t.Errorf("second update while running = %d", r.Code)
	}
	if len(e.upd.triggers) != 1 || e.upd.triggers[0] != "manual" {
		t.Errorf("triggers = %v", e.upd.triggers)
	}
	log, _ := e.db.AuditLog(t.Context(), 10)
	if len(log) != 1 || log[0].Action != "update.run" {
		t.Errorf("audit = %+v", log)
	}
	if _, err := e.db.StartRun(t.Context(), "schedule", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	r := admin.do("GET", "/api/admin/status")
	st := r.json(t)
	if r.Code != 200 || st["updater"].(map[string]any)["running"] != true || len(st["runs"].([]any)) != 1 || st["disk_free_bytes"] == nil {
		t.Errorf("status = %d %v", r.Code, st)
	}
}

func TestAdminSettings(t *testing.T) {
	e := newEnv(t)
	adm, usr := e.browser(), e.browser()
	signedIn(t, adm.login(e.admin(t), ""), "/")
	signedIn(t, usr.login(e.user(t), ""), "/")

	cur := adm.do("GET", "/api/admin/settings").json(t)
	if cur["keep"] != 2.0 || cur["mcp"].(map[string]any)["enabled"] != true {
		t.Fatalf("settings = %v", cur)
	}
	// A partial document changes only what it names.
	r := adm.send("PUT", "/api/admin/settings", `{"mcp":{"enabled":false,"rate_per_min":30,"concurrency_per_ip":2}}`)
	if r.Code != 200 || r.json(t)["keep"] != 2.0 {
		t.Fatalf("put = %d %s", r.Code, r.Body)
	}
	if m := e.settings.Get().MCP; m.Enabled || m.RatePerMin != 30 {
		t.Errorf("applied = %+v", m)
	}
	log, _ := e.db.AuditLog(t.Context(), 1)
	if len(log) != 1 || log[0].Action != "settings.update" || !strings.Contains(log[0].Detail, `"changed":["mcp"]`) {
		t.Errorf("audit = %+v", log)
	}
	// The reviewer's probe: a rejected update must not leak into the live packs,
	// which encoding/json would otherwise decode into in place.
	packs := `{"packs":[{"name":"wikipedia_en_all","flavour":"maxi"},{"name":"wiktionary_en_all","flavour":"nopic"}]}`
	if r := adm.send("PUT", "/api/admin/settings", packs); r.Code != 200 {
		t.Fatalf("set packs = %d %s", r.Code, r.Body)
	}
	if r := adm.send("PUT", "/api/admin/settings", `{"packs":[{"name":"evil pack"}],"keep":0}`); r.Code != http.StatusBadRequest {
		t.Errorf("invalid packs = %d", r.Code)
	}
	if p := e.settings.Get().Packs; len(p) != 2 || p[0].Name != "wikipedia_en_all" || p[0].Flavour != "maxi" {
		t.Errorf("live packs after a rejected update = %v", p)
	}
	for _, bad := range []string{`{"keep":0}`, `{"mcp":{"enabled":true,"rate_per_min":0,"concurrency_per_ip":1}}`, `{"colour":1}`, `nope`} {
		if r := adm.send("PUT", "/api/admin/settings", bad); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", bad, r.Code)
		}
	}
	if e.settings.Get().Keep != 2 {
		t.Error("a rejected update was applied")
	}
	if r := usr.send("PUT", "/api/admin/settings", `{"keep":5}`); r.Code != http.StatusForbidden {
		t.Errorf("user = %d", r.Code)
	}
	if r := adm.do("PUT", "/api/admin/settings", "Origin", publicURL, "Body", `{"keep":5}`); r.Code != http.StatusForbidden {
		t.Errorf("no CSRF token = %d", r.Code)
	}
}
