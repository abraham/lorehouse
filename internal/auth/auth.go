// SPDX-License-Identifier: MIT

// Package auth implements OIDC sign-in (authorization code + PKCE), server-side
// sessions, the admin step-up rule, CSRF checks and back-channel logout.
package auth

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/abraham/lorehouse/internal/store"
)

const (
	sessionCookie    = "__Host-lorehouse_session"
	loginCookiePrefx = "__Host-lorehouse_auth_"

	loginTTL          = 10 * time.Minute
	maxLoginsInFlight = 5

	SessionAbsoluteTTL = 30 * 24 * time.Hour
	SessionIdleTTL     = 7 * 24 * time.Hour
	// AdminFreshness is how recent the provider's auth_time must be for admin routes.
	AdminFreshness = 12 * time.Hour
	clockSkew      = 60 * time.Second
	// logoutMaxAge is how old a back-channel logout token's iat may be. The
	// provider sends it at logout, so anything older is a replay.
	logoutMaxAge = 5 * time.Minute
	touchEvery   = time.Minute
)

// scopes are requested from the provider. "groups" is what Authelia needs to
// release the groups claim; other providers ignore unknown scopes.
var scopes = []string{oidc.ScopeOpenID, "profile", "email", "groups"}

// Store is what sign-in needs from the database: users, sessions and the
// key for signed login cookies. *store.Store implements it.
type Store interface {
	Secret(ctx context.Context, name string, size int) ([]byte, error)
	UpsertUser(ctx context.Context, iss, sub, email, name string, now time.Time) (store.User, error)
	UserByID(ctx context.Context, id int64) (store.User, error)
	CreateSession(ctx context.Context, x store.Session) error
	Session(ctx context.Context, id string) (store.Session, error)
	TouchSession(ctx context.Context, id string, now time.Time) error
	DeleteSession(ctx context.Context, id string) error
	DeleteSessionsBySID(ctx context.Context, iss, sid string) (int64, error)
	DeleteSessionsBySubject(ctx context.Context, iss, sub string) (int64, error)
	DeleteExpiredSessions(ctx context.Context, now time.Time, idle time.Duration) (int64, error)
}

type Config struct {
	PublicURL    *url.URL
	Issuer       string // empty disables sign-in
	ClientID     string
	ClientSecret string
	GroupsClaim  string
	AdminGroup   string
	Store        Store
	Log          *slog.Logger
	HTTPClient   *http.Client     // for calls to the provider; nil uses a 15 s timeout client
	Now          func() time.Time // nil uses time.Now
}

type Auth struct {
	cfg    Config
	origin string // scheme://host[:port] of PublicURL, for the Origin check
	key    []byte // HMAC key for login cookies
	client *http.Client

	mu sync.RWMutex
	p  *provider

	jtiMu sync.Mutex
	jtis  map[string]time.Time // used back-channel logout tokens (issuer, jti) -> when to forget
}

// provider is the discovered identity provider; nil until discovery succeeds.
type provider struct {
	op          *oidc.Provider
	verifier    *oidc.IDTokenVerifier
	oauth       oauth2.Config
	endSession  string
	backchannel bool
}

func New(ctx context.Context, cfg Config) (*Auth, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = "groups"
	}
	if cfg.AdminGroup == "" {
		cfg.AdminGroup = "admins"
	}
	a := &Auth{
		cfg:    cfg,
		origin: strings.ToLower(cfg.PublicURL.Scheme + "://" + cfg.PublicURL.Host),
		client: cfg.HTTPClient,
	}
	if a.Enabled() {
		key, err := cfg.Store.Secret(ctx, "auth_cookie_hmac", 32)
		if err != nil {
			return nil, err
		}
		a.key = key
	}
	return a, nil
}

// Enabled reports whether sign-in is configured.
func (a *Auth) Enabled() bool { return a.cfg.Issuer != "" }

// Available reports whether the provider has been discovered.
func (a *Auth) Available() bool { return a.provider() != nil }

func (a *Auth) provider() *provider {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.p
}

func (a *Auth) now() time.Time { return a.cfg.Now() }

// Run discovers the provider, retrying with backoff while it's unreachable
// (public routes keep working meanwhile), and expires old sessions hourly
// whether or not the provider is reachable. It returns once ctx ends.
func (a *Auth) Run(ctx context.Context) {
	if !a.Enabled() {
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() { a.expireSessions(ctx) })
	a.discoverUntilFound(ctx)
	wg.Wait()
}

func (a *Auth) discoverUntilFound(ctx context.Context) {
	backoff := time.Second
	for a.provider() == nil {
		p, err := a.discover(ctx)
		if err == nil {
			a.mu.Lock()
			a.p = p
			a.mu.Unlock()
			a.cfg.Log.Info("identity provider discovered", "issuer", a.cfg.Issuer,
				"end_session", p.endSession != "", "backchannel_logout", p.backchannel)
			break
		}
		a.cfg.Log.Warn("identity provider unreachable; sign-in disabled until it answers", "issuer", a.cfg.Issuer, "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func (a *Auth) expireSessions(ctx context.Context) {
	for {
		if n, err := a.cfg.Store.DeleteExpiredSessions(ctx, a.now(), SessionIdleTTL); err != nil {
			a.cfg.Log.Warn("expiring sessions", "err", err)
		} else if n > 0 {
			a.cfg.Log.Info("expired sessions removed", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

func (a *Auth) discover(ctx context.Context) (*provider, error) {
	ctx = oidc.ClientContext(ctx, a.client)
	op, err := oidc.NewProvider(ctx, a.cfg.Issuer)
	if err != nil {
		return nil, err
	}
	var meta struct {
		EndSession  string `json:"end_session_endpoint"`
		Backchannel bool   `json:"backchannel_logout_supported"`
	}
	if err := op.Claims(&meta); err != nil {
		return nil, err
	}
	endpoint := op.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInHeader // client_secret_basic
	return &provider{
		op:       op,
		verifier: op.Verifier(&oidc.Config{ClientID: a.cfg.ClientID, Now: a.cfg.Now}),
		oauth: oauth2.Config{
			ClientID:     a.cfg.ClientID,
			ClientSecret: a.cfg.ClientSecret,
			Endpoint:     endpoint,
			RedirectURL:  a.cfg.PublicURL.String() + "/auth/callback",
			Scopes:       scopes,
		},
		endSession:  meta.EndSession,
		backchannel: meta.Backchannel,
	}, nil
}
