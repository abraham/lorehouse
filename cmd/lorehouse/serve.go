// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/abraham/lorehouse/internal/admin"
	"github.com/abraham/lorehouse/internal/auth"
	"github.com/abraham/lorehouse/internal/config"
	"github.com/abraham/lorehouse/internal/content"
	"github.com/abraham/lorehouse/internal/disk"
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

func serve() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration:\n%w", err)
	}
	hub := admin.NewHub()
	logs := admin.NewLogBuffer(hub)
	log := newLogger(cfg.LogLevel, logs)
	log.Info("starting", "version", version, "public_url", cfg.PublicURL.String(), "ui_embedded", ui.Embedded)
	if err := checkDataDirs(cfg.Basic); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a, err := newApp(ctx, cfg, log, hub, logs)
	if err != nil {
		return err
	}
	defer a.close()
	a.start(ctx)
	return a.serveUntil(ctx, stop)
}

// app is the server's parts, wired together by newApp. start runs its
// background work and serveUntil its listeners; close releases what's left
// once both have stopped.
type app struct {
	cfg     config.Config
	log     *slog.Logger
	hub     *admin.Hub
	metrics *metrics.Metrics
	handler http.Handler

	db       *store.Store
	titles   *titleindex.Manager
	runtime  *settings.Runtime
	authn    *auth.Auth
	sup      *kiwix.Supervisor
	upd      *updater.Updater
	userData *me.API
	adminAPI *admin.API

	background sync.WaitGroup // stops with start's context
	stopSup    context.CancelFunc
	supDone    chan struct{}
}

// newApp opens the database and the library and builds every part, without
// starting anything. On error it closes what it opened.
func newApp(ctx context.Context, cfg config.Config, log *slog.Logger, hub *admin.Hub, logs *admin.LogBuffer) (a *app, err error) {
	a = &app{cfg: cfg, log: log, hub: hub, metrics: metrics.New()}
	defer func() {
		if err != nil {
			a.close()
		}
	}()
	if err := kiwix.EnsureLibrary(cfg.LibraryPath()); err != nil {
		return nil, fmt.Errorf("create %s: %w", cfg.LibraryPath(), err)
	}
	if a.db, err = store.Open(ctx, cfg.DatabasePath()); err != nil {
		return nil, fmt.Errorf("open %s: %w", cfg.DatabasePath(), err)
	}
	if err := a.db.AbandonRuns(ctx, time.Now()); err != nil {
		return nil, err
	}
	if a.runtime, err = settings.Load(ctx, a.db, cfg.ConfigFile, log.With("component", "settings")); err != nil {
		return nil, err
	}
	a.authn, err = auth.New(ctx, auth.Config{
		PublicURL:    cfg.PublicURL,
		Issuer:       cfg.OIDCIssuer,
		ClientID:     cfg.OIDCClientID,
		ClientSecret: cfg.OIDCClientSecret,
		GroupsClaim:  cfg.OIDCGroupsClaim,
		AdminGroup:   cfg.AdminGroup,
		Store:        a.db,
		Log:          log.With("component", "auth"),
	})
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}

	mgr := &kiwix.Manager{Bin: cfg.KiwixManage, Library: cfg.LibraryPath()}
	lib, err := openLibrary(ctx, mgr, cfg, log)
	if err != nil {
		return nil, err
	}
	pins, err := a.db.Pins(ctx)
	if err != nil {
		return nil, err
	}
	var catalog atomic.Pointer[kiwix.Catalog]
	catalog.Store(kiwix.NewCatalog(lib, pins))
	log.Info("library loaded", "packs", len(catalog.Load().Packs()), "versions", len(lib.ZIMs))
	a.metrics.VersionsInstalled(len(lib.ZIMs))
	if free, err := disk.Free(cfg.DataDir); err == nil {
		a.metrics.DiskFree(free)
	}
	a.titles = &titleindex.Manager{Dir: cfg.IndexDir(), ZimDir: cfg.ZimDir(), Log: log.With("component", "titleindex"), Metrics: a.metrics}
	a.titles.Sync(lib)

	a.sup = &kiwix.Supervisor{
		Bin:         cfg.KiwixServe,
		Library:     cfg.LibraryPath(),
		Port:        cfg.KiwixPort,
		Threads:     cfg.KiwixThreads,
		SearchLimit: cfg.SearchLimit,
		Log:         log.With("component", "supervisor"),
		OnState:     a.metrics.KiwixUp,
		OnRestart:   a.metrics.KiwixRestarted,
	}
	notifier := notify.New(func() settings.Notify { return a.runtime.Get().Notify }, log.With("component", "notify"))
	a.upd = updater.New(updater.Config{
		Settings:    a.runtime,
		Store:       a.db,
		Library:     mgr,
		Server:      a.sup,
		Notifier:    notifier,
		Metrics:     a.metrics,
		Log:         log.With("component", "updater"),
		DataDir:     cfg.DataDir,
		ZimDir:      cfg.ZimDir(),
		IncomingDir: cfg.IncomingDir(),
		OnLibraryChange: func(lib *kiwix.Library, pins map[string]bool) {
			catalog.Store(kiwix.NewCatalog(lib, pins))
			a.titles.Sync(lib)
		},
		Indexes: a.titles,
		// Settings pages refetch the status when a run ends, however quick it was.
		OnRunFinished: func() { hub.Publish("run", map[string]any{}) },
	})

	a.buildHTTP(catalog.Load, notifier, logs)
	return a, nil
}

// buildHTTP builds the APIs and the handler that serves them.
func (a *app) buildHTTP(catalog func() *kiwix.Catalog, notifier *notify.Notifier, logs *admin.LogBuffer) {
	cfg, log := a.cfg, a.log
	api := content.New(content.Config{
		PublicURL:   cfg.PublicURL,
		Kiwix:       a.sup.Client(),
		Ready:       a.sup.Ready,
		Catalog:     catalog,
		Indexes:     a.titles,
		SearchLimit: cfg.SearchLimit,
		Log:         log.With("component", "content"),
	})
	a.userData = me.New(me.Config{Store: a.db, Catalog: catalog, Indexes: a.titles, Log: log.With("component", "me")})
	a.adminAPI = admin.New(admin.Config{
		Store:    a.db,
		Settings: a.runtime,
		Updater:  a.upd,
		Catalog:  catalog,
		Indexes:  a.titles,
		Notifier: notifier,
		Logs:     logs,
		Hub:      a.hub,
		Allowed:  func(r *http.Request) bool { return a.authn.StillAllowed(r, true) },
		DataDir:  cfg.DataDir,
		// Shown by whoami.
		TrustedProxies: cfg.TrustedProxies,
		AdminGroup:     cfg.AdminGroup,
		Log:            log.With("component", "admin"),
	})
	a.handler = server.New(server.Options{
		Config:     cfg,
		Log:        log,
		Metrics:    a.metrics,
		Kiwix:      kiwix.NewProxy(a.sup.Addr(), a.sup.Ready, catalog, log.With("component", "proxy")),
		Ready:      a.sup.Ready,
		UI:         ui.FS(),
		Auth:       a.authn,
		Admin:      a.adminAPI,
		Content:    api.Handler(),
		OpenSearch: api.OpenSearch,
		Me:         a.userData,
		MCP: mcp.New(mcp.Config{
			Content:     api,
			PublicURL:   cfg.PublicURL,
			Settings:    func() settings.MCP { return a.runtime.Get().MCP },
			MaxInflight: cfg.MCPMaxInflight,
			Version:     version,
			Log:         log.With("component", "mcp"),
			Metrics:     a.metrics,
		}),
	})
}

// openLibrary registers ZIMs found in the ZIM directory, drops entries whose
// file is gone, and reads library.opds.
func openLibrary(ctx context.Context, mgr *kiwix.Manager, cfg config.Config, log *slog.Logger) (*kiwix.Library, error) {
	added, removed, err := mgr.Reconcile(ctx, cfg.ZimDir())
	if err != nil {
		log.Error("library reconcile had errors", "err", err)
	}
	if len(added)+len(removed) > 0 {
		log.Info("library reconciled", "added", added, "removed", removed)
	}
	lib, err := mgr.Read()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", cfg.LibraryPath(), err)
	}
	return lib, nil
}

// start runs kiwix-serve, the background services and the update schedule.
// The services stop with ctx; kiwix-serve stops last, in serveUntil.
func (a *app) start(ctx context.Context) {
	supCtx, stopSup := context.WithCancel(context.Background())
	a.stopSup, a.supDone = stopSup, make(chan struct{})
	go func() {
		defer close(a.supDone)
		if err := a.sup.Run(supCtx); err != nil {
			a.log.Error("kiwix-serve supervisor stopped", "err", err)
		}
	}()

	if a.authn.Enabled() {
		a.background.Go(func() { a.authn.Run(ctx) })
	} else {
		a.log.Info("sign-in disabled: OIDC_ISSUER_URL is not set")
	}
	// Build missing title indexes, then any rebuilds Settings asks for;
	// suggestions fall back to kiwix-serve until each is ready.
	a.background.Go(func() { a.titles.Run(ctx) })
	a.background.Go(func() {
		a.userData.RunPurge(ctx, func() me.Retention {
			u := a.runtime.Get().Users
			return me.Retention{HistoryDays: u.HistoryRetentionDays, InactiveUserDays: u.InactiveUserDays}
		})
	})
	a.background.Go(func() { a.adminAPI.RunEvents(ctx) })

	a.upd.Start(ctx)
	if n := len(a.runtime.Get().Packs); n == 0 {
		a.log.Info("no packs configured; add them to config.yaml or Settings to download ZIMs automatically")
	} else {
		a.log.Info("updater scheduled", "packs", n, "schedule", a.runtime.Get().Schedule, "next_run", a.upd.Status().NextRun)
	}
}

// serveUntil serves HTTP until ctx ends or a listener fails, then shuts
// down in order: listeners, the updater, the background services, and
// kiwix-serve. stop cancels ctx.
func (a *app) serveUntil(ctx context.Context, stop context.CancelFunc) error {
	srv := &http.Server{
		Addr:              a.cfg.ListenAddr,
		Handler:           a.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10, // cookies and forwarding headers fit easily
		ErrorLog:          slog.NewLogLogger(a.log.Handler(), slog.LevelWarn),
	}
	// Settings event streams never go idle; end them so Shutdown doesn't wait them out.
	srv.RegisterOnShutdown(a.hub.Close)
	servers := []*http.Server{srv}
	if a.cfg.MetricsAddr != "" {
		servers = append(servers, a.metricsServer())
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		go func() { errc <- s.ListenAndServe() }()
		a.log.Info("listening", "addr", s.Addr)
	}

	var runErr error
	select {
	case <-ctx.Done():
		a.log.Info("shutting down")
	case runErr = <-errc:
	}
	stop() // a listener failure must also cancel a running update, or Wait blocks until it finishes
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, s := range servers {
		if err := s.Shutdown(shutdownCtx); err != nil {
			// Requests still running (a long /kiwix/raw download) are cut off,
			// so none outlives the database.
			a.log.Warn("closing connections still open after the shutdown timeout", "addr", s.Addr, "err", err)
			_ = s.Close()
		}
	}
	a.upd.Wait()
	a.background.Wait()
	a.stopSup()
	<-a.supDone
	if runErr != nil && !errors.Is(runErr, http.ErrServerClosed) {
		return runErr
	}
	return nil
}

func (a *app) metricsServer() *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", a.metrics.Handler())
	return &http.Server{
		Addr:              a.cfg.MetricsAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(a.log.Handler(), slog.LevelWarn),
	}
}

// close releases the title indexes and the database, after start's work
// and the listeners have stopped.
func (a *app) close() {
	if a.titles != nil {
		a.titles.Close()
	}
	if a.db != nil {
		_ = a.db.Close()
	}
}
