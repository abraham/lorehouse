// SPDX-License-Identifier: MIT

package main

import (
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/admin"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/store"
)

// newApp wires every part together: with an empty library it needs neither
// kiwix-serve nor kiwix-manage, so each API can be reached through the real
// handler.
func TestAppWiring(t *testing.T) {
	dir := t.TempDir()
	vars := map[string]string{"PUBLIC_URL": "http://localhost:8080", "TRUSTED_PROXIES": "127.0.0.1/32", "DATA_DIR": dir}
	cfg, err := config.Load(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	if err := checkDataDirs(cfg.Basic); err != nil {
		t.Fatal(err)
	}
	hub := admin.NewHub()
	a, err := newApp(t.Context(), cfg, slog.New(slog.DiscardHandler), hub, admin.NewLogBuffer(hub))
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()

	for _, tc := range []struct {
		method, target string
		want           int
		body           string // substring
	}{
		{"GET", "/healthz", 200, `"ok"`},
		{"GET", "/readyz", 503, "starting"}, // kiwix-serve isn't started
		{"GET", "/", 200, ""},
		{"GET", "/api/v1/collections", 200, `"collections"`},
		{"GET", "/api/v1/openapi.json", 200, "openapi"},
		{"GET", "/opensearch.xml", 200, "OpenSearchDescription"},
		{"GET", "/api/me", 503, "sign_in_not_configured"}, // no OIDC_ISSUER_URL
		{"GET", "/api/admin/status", 503, "sign_in_not_configured"},
		{"GET", "/kiwix/content/x/A", 503, "starting up"},
		{"GET", "/api/nope", 404, "not found"},
	} {
		w := httptest.NewRecorder()
		a.handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.target, nil))
		if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s %s = %d %.120s, want %d containing %q", tc.method, tc.target, w.Code, w.Body, tc.want, tc.body)
		}
	}
	if _, err := os.Stat(cfg.DatabasePath()); err != nil {
		t.Errorf("database not created: %v", err)
	}
}

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	b := config.Basic{DataDir: dir}
	at := time.Date(2026, 12, 20, 1, 2, 3, 0, time.UTC)
	if err := backup(b, nil, at); err == nil || !strings.Contains(err.Error(), "no database") {
		t.Errorf("backup without a database: %v", err)
	}
	db, err := store.Open(t.Context(), filepath.Join(dir, "lorehouse.db"))
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	if err := backup(b, nil, at); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "backups", "lorehouse-20261220-010203.db")
	if fi, err := os.Stat(want); err != nil || fi.Size() == 0 {
		t.Fatalf("backup file %s: %v", want, err)
	}
	if err := backup(b, nil, at); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a second backup at the same time: %v, want already exists", err)
	}
	other := filepath.Join(t.TempDir(), "copy.db")
	if err := backup(b, []string{other}, at); err != nil {
		t.Errorf("backup to a named file: %v", err)
	}
}
