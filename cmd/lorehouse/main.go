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
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/abraham/lorehouse/internal/admin"
	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/content"
	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/mcp"
	"github.com/abraham/lorehouse/internal/me"
	"github.com/abraham/lorehouse/internal/metrics"
	"github.com/abraham/lorehouse/internal/notify"
	"github.com/abraham/lorehouse/internal/server"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
	"github.com/abraham/lorehouse/internal/titleindex"
	"github.com/abraham/lorehouse/internal/ui"
	"github.com/abraham/lorehouse/internal/updater"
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
		err = backup(os.Args[2:], time.Now())
	case "serve":
		err = serve()
	case "migrate":
		err = migrate()
	case "healthcheck":
		err = healthcheck()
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

func serve() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}
	hub := admin.NewHub()
	logs := admin.NewLogBuffer(hub)
	log := newLogger(cfg.LogLevel, logs)
	log.Info("starting", "version", version, "public_url", cfg.PublicURL.String(), "ui_embedded", ui.Embedded)

	if err := checkDataDirs(cfg); err != nil {
		return err
	}
	if err := kiwix.EnsureLibrary(cfg.LibraryPath()); err != nil {
		return fmt.Errorf("create %s: %w", cfg.LibraryPath(), err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg.DatabasePath())
	if err != nil {
		return fmt.Errorf("open %s: %w", cfg.DatabasePath(), err)
	}
	defer func() { _ = db.Close() }()
	// Background services stop with ctx; shutdown waits for them before the
	// deferred closes of the title indexes and the database run.
	var background sync.WaitGroup
	authn, err := auth.New(ctx, auth.Config{
		PublicURL:    cfg.PublicURL,
		Issuer:       cfg.OIDCIssuer,
		ClientID:     cfg.OIDCClientID,
		ClientSecret: cfg.OIDCClientSecret,
		GroupsClaim:  cfg.OIDCGroupsClaim,
		AdminGroup:   cfg.AdminGroup,
		Store:        db,
		Log:          log.With("component", "auth"),
	})
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if authn.Enabled() {
		background.Go(func() { authn.Run(ctx) })
	} else {
		log.Info("sign-in disabled: OIDC_ISSUER_URL is not set")
	}

	mgr := &kiwix.Manager{Bin: cfg.KiwixManage, Library: cfg.LibraryPath()}
	added, removed, err := mgr.Reconcile(ctx, cfg.ZimDir())
	if err != nil {
		log.Error("library reconcile had errors", "err", err)
	}
	if len(added)+len(removed) > 0 {
		log.Info("library reconciled", "added", added, "removed", removed)
	}
	lib, err := mgr.Read()
	if err != nil {
		return fmt.Errorf("read %s: %w", cfg.LibraryPath(), err)
	}
	var catalog atomic.Pointer[kiwix.Catalog]
	catalog.Store(kiwix.NewCatalog(lib))
	log.Info("library loaded", "books", catalog.Load().Len())

	m := metrics.New()
	m.BooksInstalled(len(lib.Books))
	titles := &titleindex.Manager{Dir: cfg.IndexDir(), ZimDir: cfg.ZimDir(), Log: log.With("component", "titleindex"), Metrics: m}
	titles.Sync(lib)
	defer titles.Close()
	if free, err := updater.FreeBytes(cfg.DataDir); err == nil {
		m.DiskFree(free)
	}
	if err := db.AbandonRuns(ctx, time.Now()); err != nil {
		return err
	}
	runtime, err := settings.Load(ctx, db, cfg.ConfigFile, log.With("component", "settings"))
	if err != nil {
		return err
	}
	sup := &kiwix.Supervisor{
		Bin:         cfg.KiwixServe,
		Library:     cfg.LibraryPath(),
		Port:        cfg.KiwixPort,
		Threads:     cfg.KiwixThreads,
		SearchLimit: cfg.SearchLimit,
		Log:         log.With("component", "supervisor"),
		OnState:     m.KiwixUp,
		OnRestart:   m.KiwixRestarted,
	}
	supCtx, stopSup := context.WithCancel(context.Background())
	supDone := make(chan struct{})
	go func() {
		defer close(supDone)
		if err := sup.Run(supCtx); err != nil {
			log.Error("kiwix-serve supervisor stopped", "err", err)
		}
	}()

	notifier := notify.New(func() settings.Notify { return runtime.Get().Notify }, log.With("component", "notify"))
	upd := updater.New(updater.Config{
		Settings:    runtime,
		Store:       db,
		Library:     mgr,
		Server:      sup,
		Notifier:    notifier,
		Metrics:     m,
		Log:         log.With("component", "updater"),
		DataDir:     cfg.DataDir,
		ZimDir:      cfg.ZimDir(),
		IncomingDir: cfg.IncomingDir(),
		IndexDir:    cfg.IndexDir(),
		OnLibraryChange: func(lib *kiwix.Library) {
			catalog.Store(kiwix.NewCatalog(lib))
			titles.Sync(lib)
		},
		Index: titles.Build,
		// Settings pages refetch the status when a run ends, however quick it was.
		OnRunFinished: func() { hub.Publish("run", map[string]any{}) },
	})
	upd.Start(ctx)
	if n := len(runtime.Get().Packs); n == 0 {
		log.Info("no packs configured; add them to config.yaml or Settings to download ZIMs automatically")
	} else {
		log.Info("updater scheduled", "packs", n, "schedule", runtime.Get().Schedule, "next_run", upd.Status().NextRun)
	}

	// Build missing title indexes, then any rebuilds Settings asks for;
	// suggestions fall back to kiwix-serve until each is ready.
	background.Go(func() { titles.Run(ctx) })
	api := content.New(content.Config{
		PublicURL:   cfg.PublicURL,
		KiwixAddr:   sup.Addr(),
		Ready:       sup.Ready,
		Catalog:     catalog.Load,
		Indexes:     titles,
		SearchLimit: cfg.SearchLimit,
		Log:         log.With("component", "content"),
	})

	userData := me.New(me.Config{
		Store:   db,
		Catalog: catalog.Load,
		Indexes: titles,
		Log:     log.With("component", "me"),
	})
	background.Go(func() {
		userData.RunPurge(ctx, func() me.Retention {
			u := runtime.Get().Users
			return me.Retention{HistoryDays: u.HistoryRetentionDays, InactiveUserDays: u.InactiveUserDays}
		})
	})

	adminAPI := admin.New(admin.Config{
		Store:    db,
		Settings: runtime,
		Updater:  upd,
		Catalog:  catalog.Load,
		Indexes:  titles,
		Notifier: notifier,
		Logs:     logs,
		Hub:      hub,
		Allowed:  func(r *http.Request) bool { return authn.StillAllowed(r, true) },
		DataDir:  cfg.DataDir,
		// Shown by whoami.
		TrustedProxies: cfg.TrustedProxies,
		AdminGroup:     cfg.AdminGroup,
		Log:            log.With("component", "admin"),
	})
	background.Go(func() { adminAPI.RunEvents(ctx) })

	handler := server.New(server.Options{
		Config:  cfg,
		Log:     log,
		Metrics: m,
		Kiwix:   kiwix.NewProxy(sup.Addr(), sup.Ready, catalog.Load, log.With("component", "proxy")),
		Ready:   sup.Ready,
		UI:      ui.FS(),
		Auth:    authn,
		Admin:   adminAPI,

		Content:    api.Handler(),
		OpenSearch: api.OpenSearch,
		Me:         userData,
		MCP: mcp.New(mcp.Config{
			Content:     api,
			PublicURL:   cfg.PublicURL,
			Settings:    func() settings.MCP { return runtime.Get().MCP },
			MaxInflight: cfg.MCPMaxInflight,
			Version:     version,
			Log:         log.With("component", "mcp"),
			Metrics:     m,
		}),
	})
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10, // cookies and forwarding headers fit easily
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	// Settings event streams never go idle; end them so Shutdown doesn't wait them out.
	srv.RegisterOnShutdown(hub.Close)
	errc := make(chan error, 2)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.ListenAddr)

	var msrv *http.Server
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", m.Handler())
		msrv = &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       10 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       2 * time.Minute,
			MaxHeaderBytes:    16 << 10,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		}
		go func() { errc <- msrv.ListenAndServe() }()
		log.Info("metrics listening", "addr", cfg.MetricsAddr)
	}

	var runErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case err := <-errc:
		runErr = err
	}
	stop() // a listener failure must also cancel a running update, or Wait blocks until it finishes
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, s := range []*http.Server{srv, msrv} {
		if s == nil {
			continue
		}
		if err := s.Shutdown(shutdownCtx); err != nil {
			// Requests still running (a long /kiwix/raw download) are cut off,
			// so none outlives the database.
			log.Warn("closing connections still open after the shutdown timeout", "addr", s.Addr, "err", err)
			_ = s.Close()
		}
	}
	upd.Wait()
	background.Wait()
	stopSup()
	<-supDone
	if runErr != nil && !errors.Is(runErr, http.ErrServerClosed) {
		return runErr
	}
	return nil
}

// checkDataDirs creates the data layout and fails early, with the fix, when
// the running user can't write to it (a bind mount owned by another uid).
func checkDataDirs(cfg config.Config) error {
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

func dataDir() string {
	if dir := os.Getenv("DATA_DIR"); dir != "" {
		return dir
	}
	return "/data"
}

func migrate() error {
	path := filepath.Join(dataDir(), "lorehouse.db")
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
func backup(args []string, now time.Time) error {
	src := filepath.Join(dataDir(), "lorehouse.db")
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("no database to back up: %w", err)
	}
	var dst string
	if len(args) > 0 {
		dst = args[0]
	} else {
		dir := filepath.Join(dataDir(), "backups")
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

func healthcheck() error {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %s", resp.Status)
	}
	return nil
}
