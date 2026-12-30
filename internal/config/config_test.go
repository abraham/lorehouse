// SPDX-License-Identifier: MIT

package config

import (
	"os"
	"strings"
	"testing"
)

func vars(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(vars(map[string]string{
		"PUBLIC_URL":      "https://lorehouse.example.com/",
		"TRUSTED_PROXIES": "172.18.0.0/16, 10.0.0.5",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.PublicURL.String(); got != "https://lorehouse.example.com" {
		t.Errorf("PublicURL = %q", got)
	}
	if len(c.TrustedProxies) != 2 || c.TrustedProxies[1].String() != "10.0.0.5/32" {
		t.Errorf("TrustedProxies = %v", c.TrustedProxies)
	}
	if c.ListenAddr != ":8080" || c.MetricsAddr != ":9090" || c.LibraryPath() != "/data/library.opds" || c.SearchRate != 30 {
		t.Errorf("defaults: %+v", c)
	}
}

func TestLoadErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want []string
	}{
		"missing required": {map[string]string{}, []string{"PUBLIC_URL: required", "TRUSTED_PROXIES: required"}},
		"http public url":  {map[string]string{"PUBLIC_URL": "http://lorehouse.example.com", "TRUSTED_PROXIES": "10.0.0.0/8"}, []string{"must be https"}},
		"public url path":  {map[string]string{"PUBLIC_URL": "https://example.com/wiki", "TRUSTED_PROXIES": "10.0.0.0/8"}, []string{"scheme and host only"}},
		"bad cidr":         {map[string]string{"PUBLIC_URL": "https://x.example", "TRUSTED_PROXIES": "10.0.0.0/33"}, []string{`invalid CIDR or IP "10.0.0.0/33"`}},
		"bad numbers":      {map[string]string{"PUBLIC_URL": "https://x.example", "TRUSTED_PROXIES": "10.0.0.0/8", "SEARCH_RATE": "0", "KIWIX_PORT": "x"}, []string{"SEARCH_RATE", "KIWIX_PORT"}},
		"relative data":    {map[string]string{"PUBLIC_URL": "https://x.example", "TRUSTED_PROXIES": "10.0.0.0/8", "DATA_DIR": "data"}, []string{"DATA_DIR"}},
		"bad addresses": {map[string]string{"PUBLIC_URL": "https://x.example", "TRUSTED_PROXIES": "10.0.0.0/8", "LISTEN_ADDR": "8080", "METRICS_ADDR": "localhost"},
			[]string{"LISTEN_ADDR: must be host:port", "METRICS_ADDR: must be host:port"}},
		"bad log level": {map[string]string{"PUBLIC_URL": "https://x.example", "TRUSTED_PROXIES": "10.0.0.0/8", "LOG_LEVEL": "loud"},
			[]string{`LOG_LEVEL: must be debug, info, warn or error, got "loud"`}},
		// One run lists every problem, the missing and the invalid.
		"several at once": {map[string]string{"SEARCH_RATE": "x", "DATA_DIR": "data"},
			[]string{"PUBLIC_URL: required", "TRUSTED_PROXIES: required", "SEARCH_RATE", "DATA_DIR"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(vars(tc.env))
			if err == nil {
				t.Fatal("expected error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
		})
	}
}

func TestPublicURLMatchesBrowserOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://Lorehouse.Example.com:443":  "https://lorehouse.example.com",
		"https://lorehouse.example.com:8443": "https://lorehouse.example.com:8443",
		"http://localhost:80":                "http://localhost",
		"http://localhost:5173/":             "http://localhost:5173",
		"http://[::1]:80":                    "http://[::1]",
		"http://[::1]:8080":                  "http://[::1]:8080",
	} {
		c, err := Load(vars(map[string]string{"PUBLIC_URL": in, "TRUSTED_PROXIES": "10.0.0.0/8"}))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := c.PublicURL.String(); got != want {
			t.Errorf("PUBLIC_URL %s -> %s, want %s", in, got, want)
		}
	}
}

func TestLoadAllowsHTTPLocalhost(t *testing.T) {
	c, err := Load(vars(map[string]string{"PUBLIC_URL": "http://localhost:5173", "TRUSTED_PROXIES": "127.0.0.1", "METRICS_ADDR": "off"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.MetricsAddr != "" {
		t.Errorf("METRICS_ADDR=off should disable metrics, got %q", c.MetricsAddr)
	}
}

func TestLoadOIDC(t *testing.T) {
	secret := t.TempDir() + "/secret"
	if err := os.WriteFile(secret, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := func(extra map[string]string) map[string]string {
		m := map[string]string{"PUBLIC_URL": "https://x.example", "TRUSTED_PROXIES": "10.0.0.0/8"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	c, err := Load(vars(base(map[string]string{
		"OIDC_ISSUER_URL": "https://auth.example.com/", "OIDC_CLIENT_ID": "lorehouse", "OIDC_CLIENT_SECRET_FILE": secret,
	})))
	if err != nil {
		t.Fatal(err)
	}
	if !c.OIDCEnabled() || c.OIDCIssuer != "https://auth.example.com/" || c.OIDCClientSecret != "s3cret" ||
		c.OIDCGroupsClaim != "groups" || c.AdminGroup != "admins" {
		t.Errorf("oidc config = %+v", c)
	}
	if c, _ := Load(vars(base(nil))); c.OIDCEnabled() {
		t.Error("OIDC must be off without an issuer")
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"missing client":   {map[string]string{"OIDC_ISSUER_URL": "https://a.example"}, "OIDC_CLIENT_ID: required"},
		"missing secret":   {map[string]string{"OIDC_ISSUER_URL": "https://a.example", "OIDC_CLIENT_ID": "x"}, "OIDC_CLIENT_SECRET_FILE"},
		"http issuer":      {map[string]string{"OIDC_ISSUER_URL": "http://a.example", "OIDC_CLIENT_ID": "x", "OIDC_CLIENT_SECRET": "y"}, "must be an https URL"},
		"unreadable file":  {map[string]string{"OIDC_ISSUER_URL": "https://a.example", "OIDC_CLIENT_ID": "x", "OIDC_CLIENT_SECRET_FILE": "/nope"}, "OIDC_CLIENT_SECRET_FILE:"},
		"client no issuer": {map[string]string{"OIDC_CLIENT_ID": "x"}, "OIDC_ISSUER_URL: required"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(vars(base(tc.env)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v does not mention %q", err, tc.want)
			}
		})
	}
}

// The maintenance subcommands read DATA_DIR and LISTEN_ADDR only, so they work
// without the server's required variables, and still check those two.
func TestLoadBasic(t *testing.T) {
	b, err := LoadBasic(vars(map[string]string{}))
	if err != nil || b.DataDir != "/data" || b.ListenAddr != ":8080" || b.DatabasePath() != "/data/lorehouse.db" {
		t.Errorf("LoadBasic defaults = %+v, %v", b, err)
	}
	if _, err := LoadBasic(vars(map[string]string{"DATA_DIR": "rel", "LISTEN_ADDR": "x"})); err == nil ||
		!strings.Contains(err.Error(), "DATA_DIR") || !strings.Contains(err.Error(), "LISTEN_ADDR") {
		t.Errorf("LoadBasic with bad values: %v", err)
	}
}

func TestMetricsOff(t *testing.T) {
	c, err := Load(vars(map[string]string{"PUBLIC_URL": "https://x.example", "TRUSTED_PROXIES": "10.0.0.0/8", "METRICS_ADDR": "off"}))
	if err != nil || c.MetricsAddr != "" {
		t.Errorf("METRICS_ADDR=off: %q, %v", c.MetricsAddr, err)
	}
}
