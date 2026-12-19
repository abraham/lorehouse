// SPDX-License-Identifier: MIT

package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{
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
	if c.ListenAddr != ":8080" || c.MetricsAddr != ":9090" || c.LibraryPath() != "/data/library.xml" || c.SearchRate != 30 {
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
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(env(tc.env))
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

func TestLoadAllowsHTTPLocalhost(t *testing.T) {
	c, err := Load(env(map[string]string{"PUBLIC_URL": "http://localhost:5173", "TRUSTED_PROXIES": "127.0.0.1", "METRICS_ADDR": "off"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.MetricsAddr != "" {
		t.Errorf("METRICS_ADDR=off should disable metrics, got %q", c.MetricsAddr)
	}
}
