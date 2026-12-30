// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/notify"
	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
)

var fileParts = regexp.MustCompile(`^(.+)_([a-z]+)_(\d{4}-\d{2})[a-z]?\.zim$`)

// fakeLib is an in-memory library.opds; metadata comes from the file name.
type fakeLib struct {
	mu       sync.Mutex
	versions []kiwix.ZIM
	failAdd  bool
}

func (l *fakeLib) Add(_ context.Context, p string) error {
	if l.failAdd {
		return errors.New("kiwix-manage failed")
	}
	m := fileParts.FindStringSubmatch(filepath.Base(p))
	if m == nil {
		return fmt.Errorf("bad name %s", p)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.versions = append(l.versions, kiwix.ZIM{ID: "id-" + filepath.Base(p), Path: p, Name: m[1], Flavour: m[2], Language: "eng", Date: m[3] + "-01"})
	return nil
}

func (l *fakeLib) Remove(_ context.Context, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.versions = slices.DeleteFunc(l.versions, func(b kiwix.ZIM) bool { return b.ID == id })
	return nil
}

func (l *fakeLib) Read() (*kiwix.Library, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return &kiwix.Library{ZIMs: slices.Clone(l.versions)}, nil
}

// Reconcile goes by file names alone; package kiwix tests the real one.
func (l *fakeLib) Reconcile(ctx context.Context, dir string) (kiwix.Changes, error) {
	var c kiwix.Changes
	lib, _ := l.Read()
	for _, z := range lib.ZIMs {
		if !exists(z.Path) {
			_ = l.Remove(ctx, z.ID)
			c.Removed = append(c.Removed, z.Path)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.zim"))
	for _, f := range files {
		if libraryHas(lib, filepath.Base(f)) {
			continue
		}
		if err := l.Add(ctx, f); err != nil {
			c.Skipped = append(c.Skipped, kiwix.Skipped{Path: f, Reason: "bad", Err: err})
			continue
		}
		c.Added = append(c.Added, f)
	}
	return c, nil
}

func (l *fakeLib) files() []string {
	lib, _ := l.Read()
	var out []string
	for _, b := range lib.ZIMs {
		out = append(out, filepath.Base(b.Path))
	}
	slices.Sort(out)
	return out
}

// fakeServer is kiwix-serve: a reload shows exactly what's in the library.
type fakeServer struct {
	lib     *fakeLib
	reloads int
}

func (s *fakeServer) Reload(ctx context.Context, done func(context.Context) bool) error {
	s.reloads++
	if !done(ctx) {
		return errors.New("reload not visible")
	}
	return nil
}

func (s *fakeServer) HasZIM(_ context.Context, name string) (bool, error) {
	lib, _ := s.lib.Read()
	for _, b := range lib.ZIMs {
		if b.URLName() == name {
			return true, nil
		}
	}
	return false, nil
}

type uenv struct {
	t         *testing.T
	u         *Updater
	lib       *fakeLib
	srv       *fakeServer
	db        *store.Store
	st        *settings.Runtime
	zimDir    string
	incoming  string
	free      uint64
	files     map[string][]byte // served by the fake mirror
	badSum    bool
	catalog   map[string]string // pack name+flavour -> newest file
	events    []notify.Event
	indexed   []string // Indexes.Build calls, by file name
	unindexed []string // Indexes.Remove calls, by file name
	rebuilt   []string // Indexes.Rebuild calls, by file name
	changes   int
	resolved  *kiwix.Catalog // as of the last library change
	// srv.reloads at each library change: an add must reload before the pack moves to it.
	reloadsAtChange []int
	downloads       int
	block           chan struct{} // when set, catalog requests wait for it to close
	// stallFile's first request sends half the file, then waits for stall to
	// close before sending the rest in small pieces.
	stallFile     string
	stall         chan struct{}
	stalled       atomic.Bool
	mirrorGate    <-chan struct{}
	mirrorStarted chan string
	dbPath        string
	mu            sync.Mutex
}

// fakeIndexes records the updater's title index calls on its uenv.
type fakeIndexes uenv

func (f *fakeIndexes) Build(_ context.Context, p string) error {
	f.indexed = append(f.indexed, filepath.Base(p))
	return nil
}

func (f *fakeIndexes) Remove(p string) error {
	f.unindexed = append(f.unindexed, filepath.Base(p))
	return nil
}

func (f *fakeIndexes) Rebuild(p string) { f.rebuilt = append(f.rebuilt, filepath.Base(p)) }

func newUEnv(t *testing.T, s settings.Settings) *uenv {
	t.Helper()
	dir := t.TempDir()
	e := &uenv{t: t, lib: &fakeLib{}, free: 1 << 50, files: map[string][]byte{}, catalog: map[string]string{},
		zimDir: filepath.Join(dir, "zim"), incoming: filepath.Join(dir, "incoming")}
	e.srv = &fakeServer{lib: e.lib}
	for _, d := range []string{e.zimDir, e.incoming} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	e.dbPath = filepath.Join(dir, "db")
	e.db, err = store.Open(t.Context(), e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.db.Close() })
	log := slog.New(slog.DiscardHandler)

	h := httptest.NewServer(http.HandlerFunc(e.serve))
	t.Cleanup(h.Close)
	s.Catalog = h.URL + "/catalog/v2/entries"
	s.Notify.Webhook = h.URL + "/hook"
	s.MinFreeGB = 0
	e.st, err = settings.Load(t.Context(), e.db, filepath.Join(dir, "none.yaml"), log)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	e.u = New(Config{
		Settings: e.st, Store: e.db, Library: e.lib, Server: e.srv, Log: log,
		Notifier: notify.New(func() settings.Notify { return e.st.Get().Notify }, log),
		DataDir:  dir, ZimDir: e.zimDir, IncomingDir: e.incoming,
		OnLibraryChange: func(lib *kiwix.Library, pins map[string]bool) {
			e.changes++
			e.reloadsAtChange = append(e.reloadsAtChange, e.srv.reloads)
			e.resolved = kiwix.NewCatalog(lib, pins)
		},
		Indexes:   (*fakeIndexes)(e),
		FreeBytes: func(string) (uint64, error) { return e.free, nil },
	})
	return e
}

func (e *uenv) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/hook":
		var ev notify.Event
		_ = json.NewDecoder(r.Body).Decode(&ev)
		e.mu.Lock()
		e.events = append(e.events, ev)
		e.mu.Unlock()
	case r.URL.Path == "/catalog/v2/entries":
		if e.block != nil {
			<-e.block
		}
		name := r.URL.Query().Get("name")
		_, _ = fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom">`)
		for key, file := range e.catalog {
			n, flavour, _ := strings.Cut(key, "/")
			if n != name {
				continue
			}
			_, _ = fmt.Fprintf(w, `<entry><name>%s</name><flavour>%s</flavour><language>eng</language>
				<link rel="http://opds-spec.org/acquisition/open-access" type="application/x-zim" href="/meta4/%s.meta4" length="%d"/></entry>`,
				n, flavour, file, len(e.files[file]))
		}
		_, _ = fmt.Fprint(w, `</feed>`)
	case strings.HasPrefix(r.URL.Path, "/meta4/"):
		file := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/meta4/"), ".meta4")
		sum := sha256.Sum256(e.files[file])
		if e.badSum {
			sum[0] ^= 0xff
		}
		_, _ = fmt.Fprintf(w, `<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="%s"><size>%d</size>
			<hash type="sha-256">%s</hash><url priority="1">http://%s/files/%s</url></file></metalink>`,
			file, len(e.files[file]), hex.EncodeToString(sum[:]), r.Host, file)
	case strings.HasPrefix(r.URL.Path, "/files/"):
		e.mu.Lock()
		e.downloads++
		e.mu.Unlock()
		name := strings.TrimPrefix(r.URL.Path, "/files/")
		if e.mirrorGate != nil {
			e.mirrorStarted <- name
			select {
			case <-e.mirrorGate:
			case <-r.Context().Done():
				return
			}
		}
		if name == e.stallFile && r.Header.Get("Range") == "" {
			data := e.files[name]
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			_, _ = w.Write(data[:len(data)/2])
			_ = http.NewResponseController(w).Flush()
			e.stalled.Store(true)
			select {
			case <-e.stall:
			case <-r.Context().Done():
				return
			}
			for rest := data[len(data)/2:]; len(rest) > 0; rest = rest[min(1024, len(rest)):] {
				if _, err := w.Write(rest[:min(1024, len(rest))]); err != nil {
					return
				}
				_ = http.NewResponseController(w).Flush()
				time.Sleep(time.Millisecond)
			}
			return
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(e.files[name])))
	default:
		http.NotFound(w, r)
	}
}

// publish puts file in the catalog (as the newest version of its pack) and on the mirror.
func (e *uenv) publish(file string) {
	b := make([]byte, 100_000)
	_, _ = rand.Read(b)
	e.files[file] = b
	m := fileParts.FindStringSubmatch(file)
	e.catalog[m[1]+"/"+m[2]] = file
}

// installed puts file on disk and in the library, as if downloaded earlier.
func (e *uenv) installed(file string) {
	p := filepath.Join(e.zimDir, file)
	if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	_ = e.lib.Add(context.Background(), p)
}

func (e *uenv) run() []PackResult {
	e.t.Helper()
	res, err := e.u.Run(e.t.Context(), "manual")
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *uenv) kinds() []notify.Kind {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []notify.Kind
	for _, ev := range e.events {
		out = append(out, ev.Kind)
	}
	return out
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func pack(name, flavour string) settings.Pack { return settings.Pack{Name: name, Flavour: flavour} }

func withPacks(keep int, packs ...settings.Pack) settings.Settings {
	s := settings.Defaults()
	s.Keep, s.Packs = keep, packs
	return s
}

func TestRunInstallsNewVersionAndPrunesOld(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("wikipedia_en_all", "maxi")))
	e.installed("wikipedia_en_all_maxi_2026-01.zim")
	e.publish("wikipedia_en_all_maxi_2026-03.zim")

	res := e.run()
	if len(res) != 1 || res[0].Outcome != "installed" || res[0].Bytes != 100_000 || !slices.Equal(res[0].Pruned, []string{"wikipedia_en_all_maxi_2026-01.zim"}) {
		t.Fatalf("results = %+v", res)
	}
	got, _ := os.ReadFile(filepath.Join(e.zimDir, "wikipedia_en_all_maxi_2026-03.zim"))
	if string(got) != string(e.files["wikipedia_en_all_maxi_2026-03.zim"]) {
		t.Error("installed file differs from the published one")
	}
	if exists(filepath.Join(e.zimDir, "wikipedia_en_all_maxi_2026-01.zim")) {
		t.Error("old version's file not deleted")
	}
	if f := e.lib.files(); !slices.Equal(f, []string{"wikipedia_en_all_maxi_2026-03.zim"}) {
		t.Errorf("library = %v", f)
	}
	if !slices.Equal(e.indexed, []string{"wikipedia_en_all_maxi_2026-03.zim"}) || e.changes != 2 || e.srv.reloads != 2 {
		t.Errorf("indexed %v, library changes %d, reloads %d", e.indexed, e.changes, e.srv.reloads)
	}
	if !slices.Equal(e.unindexed, []string{"wikipedia_en_all_maxi_2026-01.zim"}) {
		t.Errorf("indexes removed = %v, want the pruned version's", e.unindexed)
	}
	// The pack moves to the new version after kiwix-serve reloads it, and off the
	// old version before kiwix-serve drops it.
	if !slices.Equal(e.reloadsAtChange, []int{1, 1}) {
		t.Errorf("reloads at each library change = %v, want [1 1]", e.reloadsAtChange)
	}
	if k := e.kinds(); !slices.Equal(k, []notify.Kind{notify.NewVersion}) {
		t.Errorf("notifications = %v", k)
	}
	runs, _ := e.db.Runs(t.Context(), 1)
	if runs[0].Status != "ok" || runs[0].Bytes != 100_000 || !strings.Contains(string(runs[0].Detail), `"outcome":"installed"`) {
		t.Errorf("run = %+v", runs[0])
	}
	if entries, _ := os.ReadDir(e.incoming); len(entries) != 0 {
		t.Errorf("incoming not empty: %v", entries)
	}

	// Next run: nothing new.
	if res := e.run(); res[0].Outcome != "current" || res[0].Bytes != 0 {
		t.Errorf("second run = %+v", res)
	}
}

func TestRetention(t *testing.T) {
	for name, tc := range map[string]struct {
		keep      int
		pinned    []string
		installed []string
		wantLib   []string
	}{
		"keep 2 keeps the previous version": {2, nil, []string{"p_maxi_2026-01.zim"}, []string{"p_maxi_2026-01.zim", "p_maxi_2026-03.zim"}},
		"keep 2 drops the oldest of three": {2, nil, []string{"p_maxi_2025-11.zim", "p_maxi_2026-01.zim"},
			[]string{"p_maxi_2026-01.zim", "p_maxi_2026-03.zim"}},
		"pins survive beyond keep": {1, []string{"p_maxi_2025-11.zim"}, []string{"p_maxi_2025-11.zim", "p_maxi_2026-01.zim"},
			[]string{"p_maxi_2025-11.zim", "p_maxi_2026-03.zim"}},
		"other flavours are untouched": {1, nil, []string{"p_maxi_2026-01.zim", "p_nopic_2025-01.zim"},
			[]string{"p_maxi_2026-03.zim", "p_nopic_2025-01.zim"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newUEnv(t, withPacks(tc.keep, pack("p", "maxi")))
			for _, f := range tc.installed {
				e.installed(f)
			}
			for _, f := range tc.pinned {
				_ = e.db.Pin(t.Context(), f, nil, time.Now())
			}
			e.publish("p_maxi_2026-03.zim")
			e.run()
			if got := e.lib.files(); !slices.Equal(got, tc.wantLib) {
				t.Errorf("library = %v, want %v", got, tc.wantLib)
			}
		})
	}
}

func TestLoweringKeepPrunesOnTheNextRun(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2026-01.zim")
	e.installed("p_maxi_2026-03.zim")
	e.publish("p_maxi_2026-03.zim")
	res := e.run()
	if res[0].Outcome != "current" || !slices.Equal(e.lib.files(), []string{"p_maxi_2026-03.zim"}) {
		t.Errorf("results %+v, library %v", res, e.lib.files())
	}
}

func TestNoSpaceSkipsAndKeepsEverything(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2025-01.zim")
	e.installed("p_maxi_2026-01.zim")
	e.publish("p_maxi_2026-03.zim")
	e.free = 50_000 // less than the 100 kB download

	res := e.run()
	if res[0].Outcome != "skipped_space" || !strings.Contains(res[0].Error, "not enough space") {
		t.Fatalf("results = %+v", res)
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2025-01.zim", "p_maxi_2026-01.zim"}) {
		t.Errorf("library = %v: nothing may be pruned when the new version isn't installed", got)
	}
	if k := e.kinds(); !slices.Equal(k, []notify.Kind{notify.LowDisk}) {
		t.Errorf("notifications = %v", k)
	}
	// Nothing can update until space is freed, so the run counts as failed.
	if runs, _ := e.db.Runs(t.Context(), 1); runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "not enough space") {
		t.Errorf("run = %+v", runs[0])
	}
}

func TestFailedRegistrationIsRetriedWithoutDownloading(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2026-01.zim")
	e.publish("p_maxi_2026-03.zim")
	e.lib.failAdd = true
	if res := e.run(); res[0].Outcome != "failed" || e.downloads != 1 {
		t.Fatalf("results %+v, downloads %d", res, e.downloads)
	}

	e.lib.failAdd = false
	res := e.run()
	if res[0].Outcome != "installed" || res[0].Bytes != 0 || e.downloads != 1 {
		t.Errorf("results %+v, downloads %d: the verified file on disk should be registered, not downloaded again", res, e.downloads)
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2026-03.zim"}) {
		t.Errorf("library = %v", got)
	}
}

func TestMismatchedFileOnDiskIsNotRegistered(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2026-01.zim")
	e.publish("p_maxi_2026-03.zim")
	if err := os.WriteFile(filepath.Join(e.zimDir, "p_maxi_2026-03.zim"), []byte("truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := e.run()
	if res[0].Outcome != "failed" || !strings.Contains(res[0].Error, "delete it") || e.downloads != 0 {
		t.Errorf("results %+v, downloads %d", res, e.downloads)
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2026-01.zim"}) {
		t.Errorf("library = %v", got)
	}
}

func TestRunErrorsAreRecorded(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	raw, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.ExecContext(t.Context(), `DROP TABLE pins`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.u.Run(t.Context(), "manual"); err == nil {
		t.Fatal("run succeeded without a pins table")
	}
	if runs, _ := e.db.Runs(t.Context(), 1); runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "pins") {
		t.Errorf("run = %+v, want it finished as failed", runs[0])
	}
}

func TestDownloadFailureKeepsEverything(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2025-01.zim")
	e.installed("p_maxi_2026-01.zim")
	e.publish("p_maxi_2026-03.zim")
	e.badSum = true

	res := e.run()
	if res[0].Outcome != "failed" || !strings.Contains(res[0].Error, "SHA-256") {
		t.Fatalf("results = %+v", res)
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2025-01.zim", "p_maxi_2026-01.zim"}) {
		t.Errorf("library = %v", got)
	}
	if exists(filepath.Join(e.zimDir, "p_maxi_2026-03.zim")) {
		t.Error("unverified file installed")
	}
	runs, _ := e.db.Runs(t.Context(), 1)
	if runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "p (maxi)") {
		t.Errorf("run = %+v", runs[0])
	}
	if k := e.kinds(); !slices.Equal(k, []notify.Kind{notify.Failure}) {
		t.Errorf("notifications = %v", k)
	}
}

// Kiwix adds a letter to the date when it releases a pack again in the same month.
func TestRunReplacesVersionWithLetteredOneOfSameMonth(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2026-03.zim")
	e.publish("p_maxi_2026-03a.zim")
	res := e.run()
	if res[0].Outcome != "installed" || !slices.Equal(res[0].Pruned, []string{"p_maxi_2026-03.zim"}) {
		t.Fatalf("results = %+v", res)
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2026-03a.zim"}) {
		t.Errorf("library = %v", got)
	}
}

func TestRunErrorHasALinePerPack(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("gone", "maxi"), pack("lost", "mini")))
	e.run()
	runs, _ := e.db.Runs(t.Context(), 1)
	if want := "gone (maxi): not in the catalog\nlost (mini): not in the catalog"; runs[0].Error != want {
		t.Errorf("run error = %q, want %q", runs[0].Error, want)
	}
}

func TestPackMissingFromCatalogFailsAlone(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("gone", "maxi"), pack("p", "maxi")))
	e.publish("p_maxi_2026-03.zim")
	res := e.run()
	if len(res) != 2 || res[0].Outcome != "failed" || res[1].Outcome != "installed" {
		t.Errorf("results = %+v", res)
	}
}

func TestStalePartialsAreCleanedOnlyWhenEveryTargetIsKnown(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("gone", "maxi"), pack("p", "maxi")))
	e.installed("p_maxi_2026-03.zim")
	e.publish("p_maxi_2026-03.zim")
	stale := filepath.Join(e.incoming, "x_maxi_2025-01.zim.part")
	_ = os.WriteFile(stale, nil, 0o644)
	weekAgo := time.Now().Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(stale, weekAgo, weekAgo)

	e.run() // "gone" isn't in the catalog, so its partial download can't be told apart
	if !exists(stale) {
		t.Fatal("partial removed although a pack's target is unknown")
	}
	_ = e.st.Update(t.Context(), func() settings.Settings { s := e.st.Get(); s.Packs = s.Packs[1:]; return s }())
	e.run()
	if exists(stale) {
		t.Error("stale partial kept")
	}
}

func TestOneRunAtATime(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	unlock, err := lockFile(filepath.Join(e.u.cfg.DataDir, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.u.Run(t.Context(), "manual"); !errors.Is(err, ErrLocked) {
		t.Errorf("run while another process holds the lock: %v", err)
	}
	unlock()

	e.u.running.Store(true)
	if _, err := e.u.Run(t.Context(), "manual"); !errors.Is(err, ErrBusy) {
		t.Errorf("concurrent run: %v", err)
	}
	if err := e.u.Trigger("manual"); !errors.Is(err, ErrBusy) {
		t.Errorf("trigger while running: %v", err)
	}
	e.u.running.Store(false)

	// Two triggers in a row: the first claims the run before returning.
	e2 := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e2.block = make(chan struct{})
	if err := e2.u.Trigger("manual"); err != nil {
		t.Fatal(err)
	}
	if err := e2.u.Trigger("manual"); !errors.Is(err, ErrBusy) {
		t.Errorf("second trigger: %v, want ErrBusy", err)
	}
	close(e2.block)
	e2.u.Wait()
}

func TestPlanPrune(t *testing.T) {
	b := func(f string) kiwix.ZIM { return kiwix.ZIM{Path: "/data/zim/" + f} }
	versions := []kiwix.ZIM{b("p_2025-01.zim"), b("p_2026-03.zim"), b("p_2025-06.zim")}
	names := func(bs []kiwix.ZIM) []string {
		var out []string
		for _, x := range bs {
			out = append(out, filepath.Base(x.Path))
		}
		return out
	}
	if got := names(planPrune(versions, 1, nil)); !slices.Equal(got, []string{"p_2025-06.zim", "p_2025-01.zim"}) {
		t.Errorf("keep 1 = %v", got)
	}
	if got := names(planPrune(versions, 1, map[string]bool{"p_2025-01.zim": true})); !slices.Equal(got, []string{"p_2025-06.zim"}) {
		t.Errorf("pinned = %v", got)
	}
	if got := planPrune(versions, 5, nil); len(got) != 0 {
		t.Errorf("keep 5 = %v", got)
	}
	if got := planPrune(versions[1:2], 1, nil); len(got) != 0 {
		t.Error("the only version must never be pruned")
	}
}

func TestCleanIncoming(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old, recent := 8*24*time.Hour, time.Hour
	for name, age := range map[string]time.Duration{
		"gone.zim.part": old, "gone.zim.part.state": old, "gone.zim.part.state.tmp": old,
		"cur.zim.part": old, "cur.zim.part.state": old, // the current target, paused for weeks
		"new.zim.part": recent, "keep.txt": 30 * 24 * time.Hour,
	} {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, nil, 0o644)
		_ = os.Chtimes(p, now.Add(-age), now.Add(-age))
	}
	removed, err := cleanIncoming(dir, map[string]bool{"cur.zim": true}, 7*24*time.Hour, now)
	slices.Sort(removed)
	if err != nil || !slices.Equal(removed, []string{"gone.zim.part", "gone.zim.part.state", "gone.zim.part.state.tmp"}) {
		t.Errorf("removed %v, %v", removed, err)
	}
}

// waitUntil polls cond for up to 5 s.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (u *Updater) downloading(file string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.activeDownload(file) != nil
}

// startStalled starts a run in the background and waits until the download
// of file has half arrived.
func (e *uenv) startStalled(file string) chan []PackResult {
	e.t.Helper()
	e.stallFile, e.stall = file, make(chan struct{})
	done := make(chan []PackResult, 1)
	go func() {
		res, err := e.u.Run(context.Background(), "manual")
		if err != nil {
			e.t.Error(err)
		}
		done <- res
	}()
	waitUntil(e.t, "the download to stall", func() bool { return e.stalled.Load() && e.u.downloading(file) })
	return done
}

func TestCancelDownload(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi"), pack("q", "maxi")))
	e.installed("p_maxi_2026-01.zim")
	e.publish("p_maxi_2026-03.zim")
	e.publish("q_maxi_2026-03.zim")
	done := e.startStalled("p_maxi_2026-03.zim")
	defer close(e.stall)
	if err := e.u.Cancel("unknown.zim"); !errors.Is(err, ErrNoDownload) {
		t.Errorf("cancel unknown file = %v", err)
	}
	if err := e.u.Cancel("p_maxi_2026-03.zim"); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res[0].Outcome != "cancelled" || res[1].Outcome != "installed" {
		t.Errorf("results = %+v: the run goes on with the next pack", res)
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2026-01.zim", "q_maxi_2026-03.zim"}) {
		t.Errorf("library = %v: nothing is pruned for a cancelled pack", got)
	}
	if entries, _ := os.ReadDir(e.incoming); len(entries) != 0 {
		t.Errorf("partial download kept: %v", entries)
	}
	if runs, _ := e.db.Runs(t.Context(), 1); runs[0].Status != "ok" {
		t.Errorf("run = %+v: cancelling isn't a failure", runs[0])
	}
}

func TestPauseAndResumeDownload(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.publish("p_maxi_2026-03.zim")
	done := e.startStalled("p_maxi_2026-03.zim")
	if err := e.u.Pause("p_maxi_2026-03.zim"); err != nil || !e.u.Status().Paused {
		t.Fatalf("pause = %v, status %+v", err, e.u.Status())
	}
	close(e.stall) // the rest of the file is there, but the download waits
	time.Sleep(200 * time.Millisecond)
	select {
	case res := <-done:
		t.Fatalf("finished while paused: %+v", res)
	default:
	}
	if err := e.u.Resume("p_maxi_2026-03.zim"); err != nil {
		t.Fatal(err)
	}
	if res := <-done; res[0].Outcome != "installed" {
		t.Errorf("after resume = %+v", res)
	}
	if e.u.Status().Paused || e.u.Pause("p_maxi_2026-03.zim") == nil {
		t.Error("pause state outlived the download")
	}
}

func TestDeleteVersion(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2026-01.zim")
	e.installed("p_maxi_2026-03.zim")
	e.installed("other_maxi_2026-01.zim") // not a configured pack
	_ = e.db.Pin(t.Context(), "p_maxi_2026-01.zim", nil, time.Now())

	if err := e.u.DeleteVersion(t.Context(), "p_maxi_2026-03.zim"); !errors.Is(err, ErrNewest) {
		t.Errorf("newest of a configured pack = %v", err)
	}
	if err := e.u.DeleteVersion(t.Context(), "nope.zim"); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("unknown = %v", err)
	}
	e.u.running.Store(true)
	if err := e.u.DeleteVersion(t.Context(), "p_maxi_2026-01.zim"); !errors.Is(err, ErrBusy) {
		t.Errorf("during a run = %v", err)
	}
	e.u.running.Store(false)
	for _, f := range []string{"p_maxi_2026-01.zim", "other_maxi_2026-01.zim"} {
		if err := e.u.DeleteVersion(t.Context(), f); err != nil {
			t.Fatalf("delete %s: %v", f, err)
		}
		if exists(filepath.Join(e.zimDir, f)) {
			t.Errorf("%s still on disk", f)
		}
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2026-03.zim"}) {
		t.Errorf("library = %v", got)
	}
	if pins, _ := e.db.Pins(t.Context()); len(pins) != 0 {
		t.Errorf("pins = %v", pins)
	}
}

func TestScan(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	e.installed("gone_maxi_2026-01.zim")
	e.installed("kept_maxi_2026-01.zim")
	if err := os.Remove(filepath.Join(e.zimDir, "gone_maxi_2026-01.zim")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"mine_maxi_2026-02.zim", "bad.zim"} {
		if err := os.WriteFile(filepath.Join(e.zimDir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.u.running.Store(true) // a run that's downloading doesn't stop it
	c, err := e.u.Scan(t.Context())
	if err != nil || len(c.Added) != 1 || len(c.Removed) != 1 || len(c.Skipped) != 1 {
		t.Fatalf("scan = %+v, %v", c, err)
	}
	if got := e.lib.files(); !slices.Equal(got, []string{"kept_maxi_2026-01.zim", "mine_maxi_2026-02.zim"}) {
		t.Errorf("library = %v", got)
	}
	if _, ok := e.resolved.Resolve("mine_maxi"); !ok || !slices.Equal(e.reloadsAtChange, []int{1}) {
		t.Errorf("the new pack resolves: %v, after %v reloads", ok, e.reloadsAtChange)
	}
	if !slices.Equal(e.rebuilt, []string{"mine_maxi_2026-02.zim"}) || !slices.Equal(e.unindexed, []string{"gone_maxi_2026-01.zim"}) {
		t.Errorf("indexes queued %v, removed %v", e.rebuilt, e.unindexed)
	}

	if c, err := e.u.Scan(t.Context()); err != nil || c.Any() || e.srv.reloads != 1 {
		t.Errorf("nothing new = %+v, %v after %d reloads", c, err, e.srv.reloads)
	}
	e.u.libraryMu.Lock()
	if _, err := e.u.Scan(t.Context()); !errors.Is(err, ErrLibraryBusy) {
		t.Errorf("while a pack is installed = %v", err)
	}
	e.u.libraryMu.Unlock()
}

// Listeners hear of every run, even one too quick for a poller to notice,
// and the status already says it's over.
func TestOnRunFinished(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed("p_maxi_2026-03.zim")
	e.publish("p_maxi_2026-03.zim") // nothing to do: a sub-second run
	var calls int
	e.u.cfg.OnRunFinished = func() {
		calls++
		if e.u.Status().Running {
			t.Error("still running when the run was reported finished")
		}
	}
	e.run()
	e.run()
	if calls != 2 {
		t.Errorf("%d calls for 2 runs", calls)
	}
}

func (e *uenv) nextMirrorRequest() string {
	e.t.Helper()
	select {
	case file := <-e.mirrorStarted:
		return file
	case <-time.After(5 * time.Second):
		e.t.Fatal("timed out waiting for a mirror request")
		return ""
	}
}

func TestTwoConcurrentDownloads(t *testing.T) {
	const first, second, third = "p_maxi_2026-03.zim", "q_maxi_2026-03.zim", "r_maxi_2026-03.zim"
	e := newUEnv(t, withPacks(1, pack("p", "maxi"), pack("q", "maxi"), pack("r", "maxi")))
	for _, file := range []string{first, second, third} {
		e.publish(file)
	}
	gate := make(chan struct{})
	e.mirrorGate, e.mirrorStarted = gate, make(chan string, 3)
	e.start()
	requests := []string{e.nextMirrorRequest(), e.nextMirrorRequest()}
	slices.Sort(requests)
	if !slices.Equal(requests, []string{first, second}) {
		t.Fatalf("first two requests = %v", requests)
	}
	if err := e.u.Pause(first); err != nil {
		t.Fatal(err)
	}
	if active := e.u.Status().Active; len(active) != 2 ||
		active[0].File != first || active[0].Phase != "download" || !active[0].Paused ||
		active[1].File != second || active[1].Phase != "download" || active[1].Paused {
		t.Fatalf("active packs = %+v", active)
	}
	if err := e.u.Cancel(second); err != nil {
		t.Fatal(err)
	}
	if got := e.nextMirrorRequest(); got != third || !e.u.downloading(first) {
		t.Fatalf("after cancelling %s, got %s; status = %+v", second, got, e.u.Status())
	}
	if err := e.u.Resume(first); err != nil {
		t.Fatal(err)
	}
	close(gate)
	e.u.Wait()
	if got := e.lib.files(); !slices.Equal(got, []string{first, third}) {
		t.Errorf("installed files = %v", got)
	}
}

func TestConcurrentDownloadsDoNotOvercommitDisk(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi"), pack("q", "maxi")))
	for _, file := range []string{"p_maxi_2026-03.zim", "q_maxi_2026-03.zim"} {
		e.publish(file)
	}
	gate := make(chan struct{})
	e.mirrorGate, e.mirrorStarted = gate, make(chan string, 2)
	e.u.cfg.FreeBytes = func(string) (uint64, error) {
		return 150_000 - 100_000*uint64(len(e.lib.files())), nil
	}
	e.start()
	file := e.nextMirrorRequest()
	waitUntil(t, "a pack waiting for space", func() bool {
		return slices.ContainsFunc(e.u.Status().Active, func(p PackStatus) bool {
			return p.File != file && p.Phase == "waiting_space"
		})
	})
	close(gate)
	e.u.Wait()
	if files := e.lib.files(); !slices.Equal(files, []string{file}) || e.downloads != 1 {
		t.Errorf("installed files = %v, mirror requests = %d", files, e.downloads)
	}
	if runs := e.runs(); len(runs) != 1 || runs[0].Status != "failed" || !strings.Contains(runs[0].Error, "not enough space") {
		t.Errorf("runs = %+v", runs)
	}
}

func TestBandwidthLimitIsShared(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	s := e.st.Get()
	s.BandwidthLimitMbps = 8
	if err := e.st.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	first, second := e.u.downloadLimiter(), e.u.downloadLimiter()
	if first == nil || first != second || first.Limit() != 1_000_000 {
		t.Fatalf("downloads did not share the configured bandwidth cap")
	}
	s.BandwidthLimitMbps = 4
	if err := e.st.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if got := e.u.downloadLimiter(); got != first || got.Limit() != 500_000 {
		t.Fatal("changing the limit did not update the shared limiter")
	}
}

func TestPinsNeedAnInstalledVersion(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("wikipedia_en_all", "maxi")))
	file := "wikipedia_en_all_maxi_2026-01.zim"
	e.installed(file)
	ctx := t.Context()
	if err := e.u.Pin(ctx, file); err != nil {
		t.Fatal(err)
	}
	if pins, _ := e.db.Pins(ctx); !pins[file] {
		t.Error("not pinned")
	}
	if err := e.u.Unpin(ctx, file); err != nil {
		t.Fatal(err)
	}
	if pins, _ := e.db.Pins(ctx); pins[file] {
		t.Error("still pinned")
	}
	for name, call := range map[string]func(context.Context, string) error{"Pin": e.u.Pin, "Unpin": e.u.Unpin} {
		if err := call(ctx, "wikipedia_en_all_maxi_1999-01.zim"); !errors.Is(err, ErrNotInstalled) {
			t.Errorf("%s of a version that isn't installed = %v, want ErrNotInstalled", name, err)
		}
	}
	if pins, _ := e.db.Pins(ctx); len(pins) != 0 {
		t.Errorf("pins = %v", pins)
	}
}

func (e *uenv) primary(pack string) string {
	e.t.Helper()
	p, ok := e.resolved.Resolve(pack)
	if !ok {
		e.t.Fatalf("%s isn't installed", pack)
	}
	return p.Primary.File()
}

// Pinning decides at once which version users see. A pack has one pin.
func TestPinChangesThePrimaryEdition(t *testing.T) {
	const oldest, middle, latest = "p_maxi_2026-01.zim", "p_maxi_2026-02.zim", "p_maxi_2026-03.zim"
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	for _, f := range []string{oldest, middle, latest, "other_maxi_2026-01.zim"} {
		e.installed(f)
	}
	ctx := t.Context()
	for _, step := range []struct {
		do   func(context.Context, string) error
		file string
		want string
		pins []string
	}{
		{e.u.Pin, "other_maxi_2026-01.zim", latest, []string{"other_maxi_2026-01.zim"}},
		{e.u.Pin, middle, middle, []string{"other_maxi_2026-01.zim", middle}},
		{e.u.Pin, oldest, oldest, []string{"other_maxi_2026-01.zim", oldest}},
		{e.u.Unpin, oldest, latest, []string{"other_maxi_2026-01.zim"}},
	} {
		if err := step.do(ctx, step.file); err != nil {
			t.Fatal(err)
		}
		pins, _ := e.db.Pins(ctx)
		if got := slices.Sorted(maps.Keys(pins)); e.primary("p_maxi") != step.want || !slices.Equal(got, step.pins) {
			t.Errorf("after %s: primary %s, pins %v; want %s, %v", step.file, e.primary("p_maxi"), got, step.want, step.pins)
		}
	}
}

// A new version is installed beside a pinned one, but users stay on the pin,
// even one set while the new version was downloading.
func TestUpdateKeepsAVersionPinnedDuringTheRun(t *testing.T) {
	const old, latest = "p_maxi_2026-01.zim", "p_maxi_2026-03.zim"
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.installed(old)
	e.publish(latest)
	gate := make(chan struct{})
	e.mirrorGate, e.mirrorStarted = gate, make(chan string, 1)
	e.start()
	e.nextMirrorRequest()
	if err := e.u.Pin(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	close(gate)
	e.u.Wait()
	if got := e.lib.files(); !slices.Equal(got, []string{old, latest}) || e.primary("p_maxi") != old {
		t.Errorf("library = %v, primary = %s", got, e.primary("p_maxi"))
	}
}
