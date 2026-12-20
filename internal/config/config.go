// SPDX-License-Identifier: MIT

// Package config loads Lorehouse's bootstrap configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	PublicURL      *url.URL
	ListenAddr     string
	MetricsAddr    string // empty disables the metrics listener
	TrustedProxies []netip.Prefix
	DataDir        string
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

func (c Config) DatabasePath() string { return filepath.Join(c.DataDir, "lorehouse.db") }

func (c Config) ZimDir() string      { return filepath.Join(c.DataDir, "zim") }
func (c Config) IndexDir() string    { return filepath.Join(c.DataDir, "index") }
func (c Config) IncomingDir() string { return filepath.Join(c.DataDir, "incoming") }
func (c Config) LibraryPath() string { return filepath.Join(c.DataDir, "library.xml") }

// Load reads the configuration through getenv (os.Getenv in production) and
// reports every invalid or missing value at once.
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	get := func(name, def string) string {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
		return def
	}
	num := func(name string, def, lo, hi int) int {
		raw := get(name, strconv.Itoa(def))
		n, err := strconv.Atoi(raw)
		if err != nil || n < lo || n > hi {
			errs = append(errs, fmt.Errorf("%s: must be an integer from %d to %d, got %q", name, lo, hi, raw))
			return def
		}
		return n
	}

	c := Config{
		ListenAddr:     get("LISTEN_ADDR", ":8080"),
		MetricsAddr:    get("METRICS_ADDR", ":9090"),
		DataDir:        get("DATA_DIR", "/data"),
		ConfigFile:     get("CONFIG_FILE", ""),
		LogLevel:       strings.ToLower(get("LOG_LEVEL", "info")),
		KiwixServe:     get("KIWIX_SERVE", "kiwix-serve"),
		KiwixManage:    get("KIWIX_MANAGE", "kiwix-manage"),
		KiwixPort:      num("KIWIX_PORT", 8081, 1, 65535),
		KiwixThreads:   num("KIWIX_THREADS", 8, 1, 256),
		SearchLimit:    num("SEARCH_LIMIT", 4, 1, 100),
		MCPMaxInflight: num("MCP_MAX_INFLIGHT", 32, 1, 10_000),
		SearchRate:     num("SEARCH_RATE", 30, 1, 100000),
		SuggestRate:    num("SUGGEST_RATE", 300, 1, 100000),
		ArticleRate:    num("ARTICLE_RATE", 120, 1, 100000),
		AuthRate:       num("AUTH_RATE", 30, 1, 100000),

		// Kept exactly as given: discovery requires the issuer to match byte for
		// byte, and some providers (Authentik) use a trailing slash.
		OIDCIssuer:      get("OIDC_ISSUER_URL", ""),
		OIDCClientID:    get("OIDC_CLIENT_ID", ""),
		OIDCGroupsClaim: get("OIDC_GROUPS_CLAIM", "groups"),
		AdminGroup:      get("ADMIN_GROUP", "admins"),
	}
	secret, err := secretValue(getenv, "OIDC_CLIENT_SECRET")
	if err != nil {
		errs = append(errs, err)
	}
	c.OIDCClientSecret = secret
	if c.OIDCIssuer != "" {
		if u, err := url.Parse(c.OIDCIssuer); err != nil || u.Host == "" || (u.Scheme != "https" && !isLoopback(u)) {
			errs = append(errs, fmt.Errorf("OIDC_ISSUER_URL: must be an https URL, got %q", c.OIDCIssuer))
		}
		if c.OIDCClientID == "" {
			errs = append(errs, errors.New("OIDC_CLIENT_ID: required when OIDC_ISSUER_URL is set"))
		}
		if c.OIDCClientSecret == "" {
			errs = append(errs, errors.New("OIDC_CLIENT_SECRET_FILE (or OIDC_CLIENT_SECRET): required when OIDC_ISSUER_URL is set"))
		}
	} else if c.OIDCClientID != "" || c.OIDCClientSecret != "" {
		errs = append(errs, errors.New("OIDC_ISSUER_URL: required when OIDC_CLIENT_ID or a client secret is set"))
	}
	if c.MetricsAddr == "off" {
		c.MetricsAddr = ""
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("LOG_LEVEL: must be debug, info, warn or error, got %q", c.LogLevel))
	}

	if u, err := parsePublicURL(getenv("PUBLIC_URL")); err != nil {
		errs = append(errs, fmt.Errorf("PUBLIC_URL: %w", err))
	} else {
		c.PublicURL = u
	}

	if p, err := parsePrefixes(getenv("TRUSTED_PROXIES")); err != nil {
		errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: %w", err))
	} else {
		c.TrustedProxies = p
	}

	if c.ConfigFile == "" {
		c.ConfigFile = filepath.Join(c.DataDir, "config.yaml")
	}
	if !filepath.IsAbs(c.DataDir) {
		errs = append(errs, fmt.Errorf("DATA_DIR: must be an absolute path, got %q", c.DataDir))
	}
	return c, errors.Join(errs...)
}

// parsePublicURL requires https, except for http on loopback hosts during local development.
func parsePublicURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("required (the external URL served by the homelab proxy)")
	}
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

// secretValue reads NAME_FILE (a Docker secret) or, failing that, NAME.
func secretValue(getenv func(string) string, name string) (string, error) {
	if f := strings.TrimSpace(getenv(name + "_FILE")); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("%s_FILE: %w", name, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return strings.TrimSpace(getenv(name)), nil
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
		return nil, errors.New("required (CIDRs of the homelab reverse proxy, e.g. 172.18.0.0/16)")
	}
	return out, nil
}
