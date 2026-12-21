// SPDX-License-Identifier: MIT

// Command lorehouse is an offline reader for Kiwix ZIM packs such as Wikipedia.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/abraham/lorehouse/internal/admin"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/store"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: lorehouse <command>

commands:
  serve          run the server (configured by environment variables)
  migrate        apply database migrations and exit (DATA_DIR, default /data)
  backup [file]  copy the database while the server runs; the default file is
                 DATA_DIR/backups/lorehouse-<UTC time>.db
  healthcheck    exit 0 if the local server answers /healthz (for container HEALTHCHECK)
  version        print the version
`

func main() {
	if len(os.Args) < 2 || len(os.Args) > 2 && os.Args[1] != "backup" || len(os.Args) > 3 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "backup":
		err = withBasic(func(b config.Basic) error { return backup(b, os.Args[2:], time.Now()) })
	case "serve":
		err = serve()
	case "migrate":
		err = withBasic(migrate)
	case "healthcheck":
		err = withBasic(healthcheck)
	case "version":
		fmt.Println(version)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lorehouse:", err)
		os.Exit(1)
	}
}

// newLogger logs JSON to stderr and, when logs isn't nil, keeps recent
// records for Settings → Logs.
func newLogger(level string, logs *admin.LogBuffer) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	var h slog.Handler = slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: l})
	if logs != nil {
		h = logs.Wrap(h)
	}
	return slog.New(h)
}

// checkDataDirs creates the data layout and fails early, with the fix, when
// the running user can't write to it (a bind mount owned by another uid).
func checkDataDirs(cfg config.Basic) error {
	for _, dir := range []string{cfg.DataDir, cfg.ZimDir(), cfg.IndexDir(), cfg.IncomingDir()} {
		err := os.MkdirAll(dir, 0o755)
		if err == nil {
			var f *os.File
			if f, err = os.CreateTemp(dir, ".write-test-*"); err == nil {
				_ = f.Close()
				err = os.Remove(f.Name())
			}
		}
		if err != nil {
			uid, gid := os.Getuid(), os.Getgid()
			return fmt.Errorf("%s is not writable by uid %d gid %d: %w\n"+
				"fix: on the host, run `sudo chown -R %d:%d <the directory mounted at %s>`, "+
				"or set `user: \"<uid>:<gid>\"` in compose to the directory's owner",
				dir, uid, gid, err, uid, gid, filepath.Clean(cfg.DataDir))
		}
	}
	return nil
}

// withBasic runs a maintenance subcommand with DATA_DIR and LISTEN_ADDR.
func withBasic(run func(config.Basic) error) error {
	b, err := config.LoadBasic(os.Getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}
	return run(b)
}

func migrate(b config.Basic) error {
	path := b.DatabasePath()
	db, err := store.Open(context.Background(), path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	v, err := db.Version(context.Background())
	if err != nil {
		return err
	}
	fmt.Printf("%s is at schema version %d\n", path, v)
	return nil
}

// backup copies the database to args[0], or to a new timestamped file under
// DATA_DIR/backups. It never overwrites a file.
func backup(b config.Basic, args []string, now time.Time) error {
	src := b.DatabasePath()
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("no database to back up: %w", err)
	}
	var dst string
	if len(args) > 0 {
		dst = args[0]
	} else {
		dir := filepath.Join(b.DataDir, "backups")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		dst = filepath.Join(dir, "lorehouse-"+now.UTC().Format("20060102-150405")+".db")
	}
	db, err := store.Open(context.Background(), src)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := db.Backup(context.Background(), dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s already exists; choose another file", dst)
		}
		return err
	}
	fmt.Println(dst)
	return nil
}

func healthcheck(b config.Basic) error {
	host, port, err := net.SplitHostPort(b.ListenAddr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %s", resp.Status)
	}
	return nil
}
