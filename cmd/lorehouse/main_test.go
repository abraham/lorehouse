// SPDX-License-Identifier: MIT

package main

import (
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abraham/lorehouse/internal/admin"
	"github.com/abraham/lorehouse/internal/config"
)

func TestCheckDataDirs(t *testing.T) {
	b := config.Basic{DataDir: filepath.Join(t.TempDir(), "data")}
	if err := checkDataDirs(b); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{b.ZimDir(), b.IndexDir(), b.IncomingDir()} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("%s not created: %v", d, err)
		}
	}
	if entries, _ := os.ReadDir(b.DataDir); len(entries) != 3 {
		t.Errorf("data dir holds %d entries, want only the three dirs (no write-test files)", len(entries))
	}

	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	ro := config.Basic{DataDir: filepath.Join(t.TempDir(), "ro")}
	if err := os.Mkdir(ro.DataDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro.DataDir, 0o700) })
	err := checkDataDirs(ro)
	if err == nil || !strings.Contains(err.Error(), "is not writable by uid") || !strings.Contains(err.Error(), "chown") {
		t.Errorf("an unwritable data dir: %v, want the uid and the fix", err)
	}
}

func TestHealthcheck(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())

	// A listener on all interfaces (":port") is checked through loopback.
	if err := healthcheck(config.Basic{ListenAddr: ":" + port}); err != nil {
		t.Errorf("healthy server: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := healthcheck(config.Basic{ListenAddr: "0.0.0.0:" + port}); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("unhealthy server: %v", err)
	}
	srv.Close()
	if err := healthcheck(config.Basic{ListenAddr: ":" + port}); err == nil {
		t.Error("nothing listening: no error")
	}
}

func TestMigrateCreatesTheDatabase(t *testing.T) {
	b := config.Basic{DataDir: t.TempDir()}
	if err := migrate(b); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.DatabasePath()); err != nil {
		t.Errorf("database not created: %v", err)
	}
}

func TestWithBasicChecksTheEnvironment(t *testing.T) {
	t.Setenv("DATA_DIR", "relative")
	called := false
	err := withBasic(func(config.Basic) error { called = true; return nil })
	if err == nil || called || !strings.Contains(err.Error(), "DATA_DIR") {
		t.Errorf("a relative DATA_DIR: err %v, ran %v", err, called)
	}
	t.Setenv("DATA_DIR", "/srv/lorehouse")
	var got config.Basic
	if err := withBasic(func(b config.Basic) error { got = b; return nil }); err != nil || got.DataDir != "/srv/lorehouse" || got.ListenAddr != ":8080" {
		t.Errorf("withBasic = %+v, %v", got, err)
	}
}

func TestNewLoggerLevelAndBuffer(t *testing.T) {
	logs := admin.NewLogBuffer(nil)
	log := newLogger("warn", logs)
	log.Info("below the level")
	log.Warn("kept")
	if got := logs.Records(slog.LevelInfo); len(got) != 1 || got[0].Msg != "kept" {
		t.Errorf("records = %+v, want only the warning", got)
	}
}
