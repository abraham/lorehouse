// SPDX-License-Identifier: MIT

// Package updater keeps the configured packs current: it finds each pack's
// newest version in the catalog, downloads and verifies it, registers it with
// kiwix-serve, and prunes old versions. One run at a time.
package updater

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/abraham/lorehouse/internal/disk"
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
	HasCollection(ctx context.Context, urlName string) (bool, error)
}

// Store is what the updater needs from the database: its run history and
// the pinned versions. *store.Store implements it.
type Store interface {
	StartRun(ctx context.Context, trigger string, now time.Time) (int64, error)
	FinishRun(ctx context.Context, id int64, status string, bytes int64, runErr string, detail any, now time.Time) error
	Runs(ctx context.Context, limit int) ([]store.Run, error)
	Pins(ctx context.Context) (map[string]bool, error)
	Pin(ctx context.Context, file string, now time.Time) error
	Unpin(ctx context.Context, file string) error
}

// Indexes are the title indexes, one per ZIM. *titleindex.Manager implements it.
type Indexes interface {
	Build(ctx context.Context, zimPath string) error
	Remove(zimPath string) error
}

// Metrics receives updater measurements; nil disables them.
type Metrics interface {
	DownloadProgress(delta, done, total int64, bytesPerSec, etaSeconds float64)
	DiskFree(bytes uint64)
	RunFinished(ok bool, at time.Time)
	CollectionsInstalled(n int)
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

	DataDir, ZimDir, IncomingDir string

	// OnRunFinished is called after each run is recorded, however it ended.
	OnRunFinished func()
	// OnLibraryChange is called with the new library after every add or remove.
	OnLibraryChange func(*kiwix.Library)
	// Indexes builds a new ZIM's title index before it's registered, and
	// deletes a version's index with it; nil skips both.
	Indexes Indexes

	FreeBytes       func(path string) (uint64, error) // nil uses disk.Free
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
	added   atomic.Bool // a pack was added that no run has seen yet

	dlMu      sync.Mutex
	dlFile    string             // the file being downloaded, or ""
	dlCancel  context.CancelFunc // stops it
	cancelled bool               // an admin cancelled it

	mu       sync.Mutex
	status   Status
	base     context.Context
	cron     *cron.Cron
	cronID   cron.EntryID
	packs    []settings.Pack // as of the last settings change, to notice added ones
	lastDone int64
	lastAt   time.Time
}

func New(cfg Config) *Updater {
	if cfg.Client == nil {
		// The default's dial timeout, keep-alives, proxy and HTTP/2 settings, with
		// longer TLS and response-header timeouts for slow mirrors.
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = 60 * time.Second
		t.TLSHandshakeTimeout = 30 * time.Second
		cfg.Client = &http.Client{Transport: t}
	}
	if cfg.FreeBytes == nil {
		cfg.FreeBytes = disk.Free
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
