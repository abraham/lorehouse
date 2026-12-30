// SPDX-License-Identifier: MIT

// Package config loads Lorehouse's bootstrap configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/abraham/lorehouse/internal/env"
)

// Basic is what every subcommand needs: where the data lives and where the
// server listens.
type Basic struct {
	DataDir    string
	ListenAddr string
}

func (b Basic) DatabasePath() string { return filepath.Join(b.DataDir, "lorehouse.db") }
func (b Basic) ZimDir() string       { return filepath.Join(b.DataDir, "zim") }
func (b Basic) IndexDir() string     { return filepath.Join(b.DataDir, "index") }
func (b Basic) IncomingDir() string  { return filepath.Join(b.DataDir, "incoming") }
func (b Basic) LibraryPath() string  { return filepath.Join(b.DataDir, "library.opds") }

type Config struct {
	Basic
	PublicURL      *url.URL
	MetricsAddr    string // empty disables the metrics listener
	TrustedProxies []netip.Prefix
	ConfigFile     string // seeds runtime settings on first boot
	LogLevel       string

	KiwixServe   string
	KiwixManage  string
	KiwixPort    int
	KiwixThreads int
	SearchLimit  int
	// MCPMaxInflight caps in-flight MCP requests from all clients together.
	MCPMaxInflight int

	SearchRate  int // per IP per minute: full-text search and random
	SuggestRate int // per IP per minute: typeahead
	ArticleRate int // per IP per minute: cleaned articles from /api/v1/article
	AuthRate    int // per IP per minute: /auth/* (sign-in, callback, logout)
	RequestRate int // per IP per minute: every request, under the limits above

	// OIDC sign-in. Optional as a set: without OIDC_ISSUER_URL, reading and
	// search work and sign-in answers 503.
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCGroupsClaim  string
	AdminGroup       string
}

// OIDCEnabled reports whether sign-in is configured.
func (c Config) OIDCEnabled() bool { return c.OIDCIssuer != "" }

func readBasic(r *env.Reader) Basic {
	return Basic{DataDir: r.AbsPath("DATA_DIR", "/data"), ListenAddr: r.Addr("LISTEN_ADDR", ":8080")}
}

// LoadBasic reads only DATA_DIR and LISTEN_ADDR, for the subcommands that work
// next to a server (migrate, backup, healthcheck): they don't need, or check,
// the rest of its configuration.
func LoadBasic(getenv func(string) string) (Basic, error) {
	r := env.New(getenv)
	b := readBasic(r)
	return b, r.Err()
}

// Load reads the server's configuration through getenv (os.Getenv in
// production). PUBLIC_URL and TRUSTED_PROXIES are required, and the OIDC
// variables go together; everything else has a default. Every invalid or
// missing value is reported at once.
func Load(getenv func(string) string) (Config, error) {
	r := env.New(getenv)
	c := Config{
		Basic: readBasic(r),
		PublicURL: env.Required(r, "PUBLIC_URL", "the external URL served by the homelab proxy, like https://lorehouse.example.com",
			parsePublicURL),
		TrustedProxies: env.Required(r, "TRUSTED_PROXIES", "the homelab reverse proxy's address, e.g. 172.18.0.2/32",
			parsePrefixes),
		MetricsAddr: env.Value(r, "METRICS_ADDR", ":9090", func(v string) (string, error) {
			if v == "off" {
				return "", nil
			}
			return env.ParseAddr(v)
		}),
		ConfigFile:     r.AbsPath("CONFIG_FILE", ""),
		LogLevel:       r.OneOf("LOG_LEVEL", "info", "debug", "info", "warn", "error"),
		KiwixServe:     r.String("KIWIX_SERVE", "kiwix-serve"),
		KiwixManage:    r.String("KIWIX_MANAGE", "kiwix-manage"),
		KiwixPort:      r.Int("KIWIX_PORT", 8081, 1, 65535),
		KiwixThreads:   r.Int("KIWIX_THREADS", 8, 1, 256),
		SearchLimit:    r.Int("SEARCH_LIMIT", 4, 1, 100),
		MCPMaxInflight: r.Int("MCP_MAX_INFLIGHT", 32, 1, 10_000),
		SearchRate:     r.Int("SEARCH_RATE", 30, 1, 100000),
		SuggestRate:    r.Int("SUGGEST_RATE", 300, 1, 100000),
		ArticleRate:    r.Int("ARTICLE_RATE", 120, 1, 100000),
		AuthRate:       r.Int("AUTH_RATE", 30, 1, 100000),
		RequestRate:    r.Int("REQUEST_RATE", 1200, 1, 1_000_000),

		// Kept exactly as given: discovery requires the issuer to match byte for
		// byte, and some providers (Authentik) use a trailing slash.
		OIDCIssuer:       r.String("OIDC_ISSUER_URL", ""),
		OIDCClientID:     r.String("OIDC_CLIENT_ID", ""),
		OIDCClientSecret: r.Secret("OIDC_CLIENT_SECRET"),
		OIDCGroupsClaim:  r.String("OIDC_GROUPS_CLAIM", "groups"),
		AdminGroup:       r.String("ADMIN_GROUP", "admins"),
	}
	if c.ConfigFile == "" {
		c.ConfigFile = filepath.Join(c.DataDir, "config.yaml")
	}
	checkOIDC(r, c)
	return c, r.Err()
}

// checkOIDC requires the OIDC variables as a set, and an https issuer.
func checkOIDC(r *env.Reader, c Config) {
	if c.OIDCIssuer == "" {
		if c.OIDCClientID != "" || c.OIDCClientSecret != "" {
			r.Fail("OIDC_ISSUER_URL", errors.New("required when OIDC_CLIENT_ID or a client secret is set"))
		}
		return
	}
	if u, err := url.Parse(c.OIDCIssuer); err != nil || u.Host == "" || (u.Scheme != "https" && !isLoopback(u)) {
		r.Fail("OIDC_ISSUER_URL", fmt.Errorf("must be an https URL, got %q", c.OIDCIssuer))
	}
	if c.OIDCClientID == "" {
		r.Fail("OIDC_CLIENT_ID", errors.New("required when OIDC_ISSUER_URL is set"))
	}
	if c.OIDCClientSecret == "" {
		r.Fail("OIDC_CLIENT_SECRET_FILE (or OIDC_CLIENT_SECRET)", errors.New("required when OIDC_ISSUER_URL is set"))
	}
}

// parsePublicURL requires https, except for http on loopback hosts during local development.
func parsePublicURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("must be a scheme and host only, like https://lorehouse.example.com, got %q", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u) {
			return nil, fmt.Errorf("must be https (http is only allowed for localhost), got %q", raw)
		}
	default:
		return nil, fmt.Errorf("must be https, got %q", raw)
	}
	u.Path = ""
	// Browsers send Origin with a lowercase host and without a default port;
	// normalize to the same form so the CSRF Origin check matches exactly.
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	u.Host = host
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	}
	return u, nil
}

func isLoopback(u *url.URL) bool {
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func parsePrefixes(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for f := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
		p, err := netip.ParsePrefix(f)
		if err != nil {
			a, aerr := netip.ParseAddr(f)
			if aerr != nil {
				return nil, fmt.Errorf("invalid CIDR or IP %q", f)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		out = append(out, p.Masked())
	}
	if len(out) == 0 {
		return nil, errors.New("must list at least one CIDR or IP")
	}
	return out, nil
}
