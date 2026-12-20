// SPDX-License-Identifier: MIT

// Package updater keeps the configured packs current: it finds each pack's
// newest version in the catalog, downloads and verifies it, registers it with
// kiwix-serve, and prunes old versions. One run at a time.
package updater

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/notify"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
)

// Library is library.xml through kiwix-manage.
type Library interface {
	Add(ctx context.Context, zimPath string) error
	Remove(ctx context.Context, id string) error
	Read() (*kiwix.Library, error)
}

// Server is the running kiwix-serve.
type Server interface {
	Reload(ctx context.Context, done func(context.Context) bool) error
	HasBook(ctx context.Context, urlName string) (bool, error)
}

// Store is what the updater needs from the database: its run history and
// the pinned versions. *store.Store implements it.
type Store interface {
	StartRun(ctx context.Context, trigger string, now time.Time) (int64, error)
	FinishRun(ctx context.Context, id int64, status string, bytes int64, runErr string, detail any, now time.Time) error
	Runs(ctx context.Context, limit int) ([]store.Run, error)
	Pins(ctx context.Context) (map[string]bool, error)
	Unpin(ctx context.Context, file string) error
}

// Metrics receives updater measurements; nil disables them.
type Metrics interface {
	DownloadProgress(delta, done, total int64, bytesPerSec, etaSeconds float64)
	DiskFree(bytes uint64)
	RunFinished(ok bool, at time.Time)
	BooksInstalled(n int)
}

type Config struct {
	Settings *settings.Runtime
	Store    Store
	Library  Library
	Server   Server
	Notifier *notify.Notifier
	Metrics  Metrics
	Log      *slog.Logger
	Client   *http.Client // catalog, meta4 and downloads; nil uses a client with sensible timeouts

	DataDir, ZimDir, IncomingDir, IndexDir string

	// OnRunFinished is called after each run is recorded, however it ended.
	OnRunFinished func()
	// OnLibraryChange is called with the new library after every add or remove.
	OnLibraryChange func(*kiwix.Library)
	// Index builds the title index for a new ZIM before it's registered; nil skips it.
	Index func(ctx context.Context, zimPath string) error

	FreeBytes       func(path string) (uint64, error) // nil uses statfs
	CheckpointEvery int64                             // downloader checkpoint interval; 0 = 1 GiB
	ReloadTimeout   time.Duration                     // wait for kiwix-serve to show a change; 0 = 60 s
	Now             func() time.Time
}

var (
	// ErrNoDownload means no download of that file is in progress.
	ErrNoDownload = errors.New("no such download in progress")
	// ErrNotInstalled means no installed ZIM has that file name.
	ErrNotInstalled = errors.New("no such version installed")
	// ErrNewest refuses to delete what the next update would download again.
	ErrNewest = errors.New("this is the newest version of a configured pack; remove the pack first")

	errCancelled = errors.New("download cancelled")
)

// ErrBusy means a run is already in progress.
var ErrBusy = errors.New("an update is already running")

// Status is the live state shown in Settings.
type Status struct {
	Running     bool      `json:"running"`
	Trigger     string    `json:"trigger,omitempty"`
	StartedAt   time.Time `json:"started_at,omitzero"`
	Pack        string    `json:"pack,omitempty"`
	File        string    `json:"file,omitempty"`
	Phase       string    `json:"phase,omitempty"` // catalog, download, index, register, prune
	Done        int64     `json:"done,omitempty"`
	Total       int64     `json:"total,omitempty"`
	BytesPerSec float64   `json:"bytes_per_sec,omitempty"`
	ETASeconds  float64   `json:"eta_seconds,omitempty"`
	Paused      bool      `json:"paused,omitempty"` // an admin paused the download
	NextRun     time.Time `json:"next_run,omitzero"`
}

// PackResult is one pack's outcome, stored with the run.
type PackResult struct {
	Pack    string   `json:"pack"`
	File    string   `json:"file,omitempty"`
	Outcome string   `json:"outcome"` // current, installed, skipped_space, failed
	Bytes   int64    `json:"bytes,omitempty"`
	Pruned  []string `json:"pruned,omitempty"`
	Error   string   `json:"error,omitempty"`
}

type Updater struct {
	cfg     Config
	running atomic.Bool
	wg      sync.WaitGroup
	paused  atomic.Bool // the current download waits, as in quiet hours

	dlMu      sync.Mutex
	dlFile    string             // the file being downloaded, or ""
	dlCancel  context.CancelFunc // stops it
	cancelled bool               // an admin cancelled it

	mu       sync.Mutex
	status   Status
	base     context.Context
	cron     *cron.Cron
	cronID   cron.EntryID
	lastDone int64
	lastAt   time.Time
}

func New(cfg Config) *Updater {
	if cfg.Client == nil {
		cfg.Client = &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 60 * time.Second,
			TLSHandshakeTimeout:   30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
		}}
	}
	if cfg.FreeBytes == nil {
		cfg.FreeBytes = FreeBytes
	}
	if cfg.ReloadTimeout == 0 {
		cfg.ReloadTimeout = 60 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Updater{cfg: cfg, base: context.Background()}
}

func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.status
	if u.cron != nil {
		s.NextRun = u.cron.Entry(u.cronID).Next
	}
	return s
}

func (u *Updater) setStatus(f func(*Status)) {
	u.mu.Lock()
	f(&u.status)
	u.mu.Unlock()
}

// Start runs the schedule from settings until ctx ends, rescheduling when settings change.
func (u *Updater) Start(ctx context.Context) {
	u.mu.Lock()
	u.base = ctx
	u.cron = cron.New()
	u.mu.Unlock()
	u.restoreLastRun(ctx)
	u.reschedule(u.cfg.Settings.Get().Schedule)
	u.cfg.Settings.OnChange(func(s settings.Settings) { u.reschedule(s.Schedule) })
	u.cron.Start()
	go func() {
		<-ctx.Done()
		<-u.cron.Stop().Done()
	}()
}

// restoreLastRun sets the last-run metrics from the database, so a restart
// doesn't look like a failed run to alerting.
func (u *Updater) restoreLastRun(ctx context.Context) {
	if u.cfg.Metrics == nil {
		return
	}
	runs, err := u.cfg.Store.Runs(ctx, 50)
	if err != nil {
		u.cfg.Log.Warn("reading last update run", "err", err)
		return
	}
	for _, r := range runs {
		if r.Status == "ok" || r.Status == "failed" {
			u.cfg.Metrics.RunFinished(r.Status == "ok", r.FinishedAt)
			return
		}
	}
}

func (u *Updater) reschedule(spec string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.cronID != 0 {
		u.cron.Remove(u.cronID)
	}
	id, err := u.cron.AddFunc(spec, func() { _ = u.Trigger("schedule") })
	if err != nil {
		u.cfg.Log.Error("invalid update schedule", "schedule", spec, "err", err)
		u.cronID = 0
		return
	}
	u.cronID = id
}

// Trigger starts a run in the background, or returns ErrBusy. It claims the
// run before returning, so of two concurrent triggers only one succeeds.
func (u *Updater) Trigger(trigger string) error {
	if !u.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	u.mu.Lock()
	ctx := u.base
	u.mu.Unlock()
	u.wg.Add(1)
	go func() {
		defer u.wg.Done()
		defer u.running.Store(false)
		if _, err := u.run(ctx, trigger); err != nil {
			u.cfg.Log.Error("update run failed", "err", err)
		}
	}()
	return nil
}

// Wait blocks until background runs have stopped, so an interrupted download
// has written its checkpoint before the process exits.
func (u *Updater) Wait() { u.wg.Wait() }

// Run updates every configured pack once.
func (u *Updater) Run(ctx context.Context, trigger string) ([]PackResult, error) {
	if !u.running.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	defer u.running.Store(false)
	return u.run(ctx, trigger)
}

func (u *Updater) run(ctx context.Context, trigger string) ([]PackResult, error) {
	unlock, err := lockFile(filepath.Join(u.cfg.DataDir, ".lock"))
	if err != nil {
		return nil, err
	}
	defer unlock()

	s := u.cfg.Settings.Get()
	start := u.cfg.Now()
	runID, err := u.cfg.Store.StartRun(ctx, trigger, start)
	if err != nil {
		return nil, err
	}
	u.setStatus(func(st *Status) { *st = Status{Running: true, Trigger: trigger, StartedAt: start} })
	defer u.setStatus(func(st *Status) { *st = Status{} })
	u.cfg.Log.Info("update started", "trigger", trigger, "packs", len(s.Packs))

	var results []PackResult
	var total int64
	failed, skipped := 0, 0
	// Every return after StartRun goes through FinishRun below, so no run stays "running".
	pins, runErr := u.cfg.Store.Pins(ctx)
	if runErr == nil {
		for _, p := range s.Packs {
			if ctx.Err() != nil {
				break
			}
			r := u.updatePack(ctx, s, p, pins)
			results = append(results, r)
			total += r.Bytes
			switch r.Outcome {
			case "failed":
				failed++
			case "skipped_space":
				skipped++
			}
		}
		if ctx.Err() == nil {
			u.cleanIncoming(results)
		}
	}

	// A pack skipped for space counts as a failure: nothing can update until
	// space is freed, so Healthchecks and the last-run metric must say so.
	status, summary, errText := "ok", fmt.Sprintf("%d pack(s) checked", len(results)), errorSummary(results)
	switch {
	case ctx.Err() != nil:
		status, summary = "interrupted", "interrupted by shutdown"
	case runErr != nil:
		status, summary, errText = "failed", runErr.Error(), runErr.Error()
	case failed+skipped > 0:
		status, summary = "failed", fmt.Sprintf("%d of %d pack(s) failed, %d skipped for lack of space", failed, len(results), skipped)
	}
	// Record the run even when ctx is done, so the history shows the interruption.
	if err := u.cfg.Store.FinishRun(context.WithoutCancel(ctx), runID, status, total, errText, map[string]any{"packs": results}, u.cfg.Now()); err != nil {
		u.cfg.Log.Error("recording update run", "err", err)
	}
	// Status() must say "not running" by the time listeners hear of it.
	u.setStatus(func(st *Status) { *st = Status{} })
	if u.cfg.OnRunFinished != nil {
		u.cfg.OnRunFinished()
	}
	if status != "interrupted" {
		if u.cfg.Metrics != nil {
			u.cfg.Metrics.RunFinished(status == "ok", u.cfg.Now())
		}
		u.cfg.Notifier.Heartbeat(ctx, status == "ok", summary)
	}
	u.cfg.Log.Info("update finished", "status", status, "summary", summary, "bytes", total, "took", u.cfg.Now().Sub(start).Round(time.Second).String())
	return results, runErr
}

// staleAfter is how long a partial download that isn't a current target is kept.
const staleAfter = 7 * 24 * time.Hour

// cleanIncoming deletes stale partial downloads that no pack needs any more.
// It only runs when every pack's newest version is known, so the partial
// download of a pack whose catalog lookup failed is never mistaken for junk.
func (u *Updater) cleanIncoming(results []PackResult) {
	targets := map[string]bool{}
	for _, r := range results {
		if r.File == "" {
			return
		}
		targets[r.File] = true
	}
	removed, err := cleanIncoming(u.cfg.IncomingDir, targets, staleAfter, u.cfg.Now())
	if err != nil {
		u.cfg.Log.Warn("cleaning incoming downloads", "err", err)
	} else if len(removed) > 0 {
		u.cfg.Log.Info("removed abandoned partial downloads", "files", removed)
	}
}

func errorSummary(rs []PackResult) string {
	var errs []string
	for _, r := range rs {
		if r.Error != "" {
			errs = append(errs, r.Pack+": "+r.Error)
		}
	}
	return strings.Join(errs, "; ")
}

func (u *Updater) updatePack(ctx context.Context, s settings.Settings, p settings.Pack, pins map[string]bool) (res PackResult) {
	res = PackResult{Pack: p.String()}
	log := u.cfg.Log.With("pack", p.String())
	fail := func(err error) PackResult {
		res.Outcome, res.Error = "failed", err.Error()
		if ctx.Err() != nil {
			log.Info("pack update interrupted", "err", err)
		} else {
			log.Error("pack update failed", "err", err)
			u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.Failure, Title: "Lorehouse update failed",
				Message: fmt.Sprintf("%s: %v", p, err)})
		}
		return res
	}
	u.setStatus(func(st *Status) { st.Pack, st.File, st.Phase, st.Done, st.Total = p.String(), "", "catalog", 0, 0 })

	rel, err := fetchRelease(ctx, u.cfg.Client, s.Catalog, p)
	if err != nil {
		return fail(err)
	}
	res.File = rel.File
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return fail(err)
	}

	if libraryHas(lib, rel.File) {
		res.Outcome = "current"
	} else {
		installed, skip, err := u.install(ctx, s, rel, log)
		if errors.Is(err, errCancelled) {
			res.Outcome = "cancelled" // an admin's choice, not a failure; nothing is pruned
			return res
		}
		if err != nil {
			return fail(err)
		}
		if skip != "" {
			res.Outcome, res.Error = "skipped_space", skip
			return res // never prune when the new version isn't in place
		}
		res.Outcome, res.Bytes = "installed", installed
		u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.NewVersion, Title: "New version installed",
			Message: fmt.Sprintf("%s: %s is ready", p, rel.File)})
	}

	// The newest catalog version is registered, so older ones can go.
	pruned, err := u.prune(ctx, s, rel, pins, log)
	res.Pruned = pruned
	if err != nil {
		return fail(fmt.Errorf("pruning: %w", err))
	}
	return res
}

// install downloads, verifies and registers rel. A non-empty skip reason
// means there wasn't enough space and nothing was changed.
func (u *Updater) install(ctx context.Context, s settings.Settings, rel Release, log *slog.Logger) (int64, string, error) {
	final := filepath.Join(u.cfg.ZimDir, rel.File)
	if _, err := os.Stat(final); err == nil {
		// An earlier run verified and moved the file but failed to register it.
		return 0, "", u.registerExisting(ctx, rel, final, log)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, "", err
	}

	var partSize int64
	if fi, err := os.Stat(filepath.Join(u.cfg.IncomingDir, rel.File+".part")); err == nil {
		partSize = fi.Size()
	}
	free, err := u.cfg.FreeBytes(u.cfg.IncomingDir)
	if err != nil {
		return 0, "", fmt.Errorf("checking free space: %w", err)
	}
	if u.cfg.Metrics != nil {
		u.cfg.Metrics.DiskFree(free)
	}
	need := max(rel.Length-partSize, 0) + int64(s.MinFreeGB*1e9)
	if int64(free) < need {
		msg := fmt.Sprintf("not enough space for %s: need %s, have %s", rel.File, humanBytes(need), humanBytes(int64(free)))
		log.Warn(msg)
		u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.LowDisk, Title: "Lorehouse is low on disk space", Message: msg})
		return 0, msg, nil
	}

	m4, err := u.meta4(ctx, rel)
	if err != nil {
		return 0, "", err
	}
	u.setStatus(func(st *Status) { st.File, st.Phase, st.Total = rel.File, "download", m4.Size })
	u.mu.Lock()
	u.lastDone, u.lastAt = partSize, u.cfg.Now()
	u.mu.Unlock()
	d := &Downloader{
		Client:          u.cfg.Client,
		Dir:             u.cfg.IncomingDir,
		CheckpointEvery: u.cfg.CheckpointEvery,
		Limit:           func() float64 { return u.cfg.Settings.Get().BandwidthLimitMbps * 125_000 },
		Quiet: func(now time.Time) (bool, time.Time) {
			if u.paused.Load() {
				return true, now.Add(time.Second)
			}
			q, _ := settings.ParseQuietHours(u.cfg.Settings.Get().QuietHours)
			return q.Active(now)
		},
		Progress: u.progress,
		Log:      log,
	}
	log.Info("downloading", "file", rel.File, "size", m4.Size, "mirrors", len(m4.Mirrors))
	dctx, cancel := context.WithCancel(ctx)
	u.dlMu.Lock()
	u.dlFile, u.dlCancel, u.cancelled = rel.File, cancel, false
	u.paused.Store(false) // a pause belongs to one download, never the next
	u.dlMu.Unlock()
	u.setStatus(func(st *Status) { st.Paused = false })
	part, err := d.Fetch(dctx, Target{Name: m4.Name, Size: m4.Size, SHA256: m4.SHA256, Mirrors: m4.Mirrors, Meta4: rel.Meta4})
	u.dlMu.Lock()
	cancelled := u.cancelled && ctx.Err() == nil
	u.dlFile, u.dlCancel, u.cancelled = "", nil, false
	u.paused.Store(false)
	u.dlMu.Unlock()
	cancel()
	u.setStatus(func(st *Status) { st.Paused = false })
	if cancelled {
		for _, f := range []string{rel.File + ".part", rel.File + ".part.state"} {
			_ = os.Remove(filepath.Join(u.cfg.IncomingDir, f))
		}
		log.Info("download cancelled; partial download deleted", "file", rel.File)
		return 0, "", errCancelled
	}
	if err != nil {
		return 0, "", err
	}
	if err := moveFile(part, final); err != nil {
		return 0, "", err
	}
	log.Info("download verified", "file", final)
	if err := u.register(ctx, rel, final, log); err != nil {
		return 0, "", err
	}
	return m4.Size, "", nil
}

func (u *Updater) meta4(ctx context.Context, rel Release) (Meta4, error) {
	m4, err := fetchMeta4(ctx, u.cfg.Client, rel.Meta4)
	if err != nil {
		return m4, err
	}
	if m4.Name != rel.File {
		return m4, fmt.Errorf("meta4 describes %s, expected %s", m4.Name, rel.File)
	}
	return m4, nil
}

// registerExisting checks a file already in the ZIM directory against the
// catalog's size and SHA-256 and registers it, instead of downloading it again.
func (u *Updater) registerExisting(ctx context.Context, rel Release, final string, log *slog.Logger) error {
	m4, err := u.meta4(ctx, rel)
	if err != nil {
		return err
	}
	u.setStatus(func(st *Status) { st.File, st.Phase = rel.File, "verify" })
	log.Info("new version is already on disk but not registered; verifying it", "file", final)
	if err := verifyFile(ctx, final, m4.Size, m4.SHA256); err != nil {
		return fmt.Errorf("%s is already on disk but %w; delete it to download it again", final, err)
	}
	return u.register(ctx, rel, final, log)
}

// register indexes and adds a verified file, then reloads kiwix-serve.
func (u *Updater) register(ctx context.Context, rel Release, final string, log *slog.Logger) error {
	if u.cfg.Index != nil {
		u.setStatus(func(st *Status) { st.Phase = "index" })
		if err := u.cfg.Index(ctx, final); err != nil {
			// Suggestions fall back to kiwix-serve until the index exists.
			log.Error("title index failed; registering anyway", "err", err)
			u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.Failure, Title: "Title index failed",
				Message: fmt.Sprintf("%s: %v", rel.File, err)})
		}
	}

	u.setStatus(func(st *Status) { st.Phase = "register" })
	if err := u.cfg.Library.Add(ctx, final); err != nil {
		return err
	}
	// Move the undated alias only once kiwix-serve has the new book, so it never
	// points at a book kiwix-serve doesn't serve yet. If the reload fails, still
	// move it: library.xml has the book, and the next kiwix-serve start loads it.
	rerr := u.reload(ctx, urlName(rel.File), true)
	if err := u.libraryChanged(); err != nil {
		return err
	}
	return rerr
}

func (u *Updater) prune(ctx context.Context, s settings.Settings, rel Release, pins map[string]bool, log *slog.Logger) ([]string, error) {
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return nil, err
	}
	doomed := planPrune(packBooks(lib, rel), s.Keep, pins)
	if len(doomed) == 0 {
		return nil, nil
	}
	u.setStatus(func(st *Status) { st.Phase = "prune" })
	var pruned []string
	for _, b := range doomed {
		if err := u.removeBook(ctx, b); err != nil {
			return pruned, err
		}
		pruned = append(pruned, filepath.Base(b.Path))
		log.Info("old version pruned", "file", b.Path)
	}
	return pruned, nil
}

// removeBook unregisters a book, then deletes its file (if Lorehouse manages
// it) and its index.
func (u *Updater) removeBook(ctx context.Context, b kiwix.Book) error {
	if err := u.cfg.Library.Remove(ctx, b.ID); err != nil {
		return err
	}
	// Unlike an add, move the alias off the old book before kiwix-serve drops it.
	if err := u.libraryChanged(); err != nil {
		return err
	}
	if err := u.reload(ctx, b.URLName(), false); err != nil {
		return err
	}
	// Only delete files Lorehouse manages; a book registered from elsewhere is just unlisted.
	if filepath.Dir(filepath.Clean(b.Path)) == filepath.Clean(u.cfg.ZimDir) {
		if err := os.Remove(b.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	idx, _ := filepath.Glob(filepath.Join(u.cfg.IndexDir, b.URLName()+".*"))
	for _, f := range idx {
		_ = os.Remove(f)
	}
	return nil
}

// Pause holds the download of file, keeping its progress, until Resume.
func (u *Updater) Pause(file string) error { return u.setPaused(file, true) }

func (u *Updater) Resume(file string) error { return u.setPaused(file, false) }

// setPaused checks the download and sets the flag under one lock, so a pause
// can't land after its download ended and hold up the next one.
func (u *Updater) setPaused(file string, paused bool) error {
	u.dlMu.Lock()
	if file == "" || u.dlFile != file {
		u.dlMu.Unlock()
		return ErrNoDownload
	}
	u.paused.Store(paused)
	u.dlMu.Unlock()
	u.setStatus(func(st *Status) { st.Paused = paused })
	return nil
}

// Cancel stops the download of file and deletes what was downloaded. The
// run goes on with the next pack; the next run starts the file afresh.
func (u *Updater) Cancel(file string) error {
	u.dlMu.Lock()
	defer u.dlMu.Unlock()
	if file == "" || u.dlFile != file || u.dlCancel == nil {
		return ErrNoDownload
	}
	u.cancelled = true
	u.dlCancel()
	return nil
}

func (u *Updater) downloading(file string) bool {
	u.dlMu.Lock()
	defer u.dlMu.Unlock()
	return file != "" && u.dlFile == file
}

// DeleteVersion removes an installed version and its index. It refuses the
// newest installed version of a configured pack (the next update would only
// download it again) and waits for no run: it fails with ErrBusy during one.
func (u *Updater) DeleteVersion(ctx context.Context, file string) error {
	if !u.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer u.running.Store(false)
	unlock, err := lockFile(filepath.Join(u.cfg.DataDir, ".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(lib.Books, func(b kiwix.Book) bool { return filepath.Base(b.Path) == file })
	if idx < 0 {
		return ErrNotInstalled
	}
	b := lib.Books[idx]
	for _, p := range u.cfg.Settings.Get().Packs {
		if p.Name != b.Name || p.Flavour != b.Flavour {
			continue
		}
		versions := packBooks(lib, Release{Pack: p, Lang: b.Language})
		newest := slices.MaxFunc(versions, func(x, y kiwix.Book) int { return strings.Compare(versionKey(x), versionKey(y)) })
		if newest.Path == b.Path {
			return ErrNewest
		}
	}
	ctx = context.WithoutCancel(ctx) // finish once started: library.xml, reload and files go together
	if err := u.removeBook(ctx, b); err != nil {
		return err
	}
	if err := u.cfg.Store.Unpin(ctx, file); err != nil {
		return err
	}
	u.cfg.Log.Info("version deleted", "file", b.Path)
	return nil
}

func (u *Updater) libraryChanged() error {
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return err
	}
	if u.cfg.OnLibraryChange != nil {
		u.cfg.OnLibraryChange(lib)
	}
	if u.cfg.Metrics != nil {
		u.cfg.Metrics.BooksInstalled(len(lib.Books))
	}
	return nil
}

// reload tells kiwix-serve to reread library.xml and waits until the book is
// (or isn't) listed. When kiwix-serve isn't running, its next start reads the file anyway.
func (u *Updater) reload(ctx context.Context, name string, want bool) error {
	ctx, cancel := context.WithTimeout(ctx, u.cfg.ReloadTimeout)
	defer cancel()
	err := u.cfg.Server.Reload(ctx, func(ctx context.Context) bool {
		has, err := u.cfg.Server.HasBook(ctx, name)
		return err == nil && has == want
	})
	if errors.Is(err, kiwix.ErrNotRunning) {
		u.cfg.Log.Warn("kiwix-serve isn't running; it will load the library when it starts")
		return nil
	}
	return err
}

func (u *Updater) progress(done, total int64) {
	now := u.cfg.Now()
	u.mu.Lock()
	elapsed := now.Sub(u.lastAt)
	if elapsed < time.Second && done < total {
		u.mu.Unlock()
		return
	}
	delta := max(done-u.lastDone, 0)
	speed := float64(delta) / max(elapsed.Seconds(), 0.001)
	if u.status.BytesPerSec > 0 {
		speed = 0.3*speed + 0.7*u.status.BytesPerSec
	}
	eta := 0.0
	if speed > 0 {
		eta = float64(total-done) / speed
	}
	u.status.Done, u.status.Total, u.status.BytesPerSec, u.status.ETASeconds = done, total, speed, eta
	u.lastDone, u.lastAt = done, now
	u.mu.Unlock()
	if u.cfg.Metrics != nil {
		u.cfg.Metrics.DownloadProgress(delta, done, total, speed, eta)
	}
}

func libraryHas(lib *kiwix.Library, file string) bool {
	for _, b := range lib.Books {
		if filepath.Base(b.Path) == file {
			return true
		}
	}
	return false
}

func urlName(file string) string { return kiwix.Book{Path: file}.URLName() }
