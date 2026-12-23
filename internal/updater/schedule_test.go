// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/settings"
	"github.com/abraham/lorehouse/internal/store"
)

type fakeMetrics struct {
	Metrics
	ok bool
	at time.Time
}

func (m *fakeMetrics) RunFinished(ok bool, at time.Time) { m.ok, m.at = ok, at }

func TestLastRunMetricsSkipInterruptedRuns(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	finished := time.Unix(1_800_000_000, 0)
	for _, status := range []string{"ok", "interrupted"} {
		id, err := e.db.StartRun(t.Context(), "schedule", finished.Add(-time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if err := e.db.FinishRun(t.Context(), id, status, 0, "", nil, finished); err != nil {
			t.Fatal(err)
		}
	}
	m := &fakeMetrics{}
	e.u.cfg.Metrics = m
	e.u.restoreLastRun(t.Context())
	if !m.ok || !m.at.Equal(finished) {
		t.Errorf("restored ok=%v at=%v, want the last finished run", m.ok, m.at)
	}
}

// nextRun waits for the scheduler to have computed the next run.
func nextRun(t *testing.T, u *Updater, want func(time.Time) bool) time.Time {
	t.Helper()
	var next time.Time
	for range 200 {
		if next = u.Status().NextRun; want(next) {
			return next
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("next run = %v", next)
	return next
}

func TestScheduleFollowsSettings(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	s := e.st.Get()
	s.Schedule = "15 3 * * *"
	if err := e.st.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.u.Start(ctx)

	at := func(h, m int) func(time.Time) bool {
		return func(n time.Time) bool { return !n.IsZero() && n.Hour() == h && n.Minute() == m }
	}
	first := nextRun(t, e.u, at(3, 15))
	if d := time.Until(first); d <= 0 || d > 24*time.Hour {
		t.Errorf("next run %v isn't within the next day", first)
	}

	// Changing the schedule in Settings replaces the entry; it doesn't add one.
	s.Schedule = "30 2 * * *"
	if err := e.st.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	nextRun(t, e.u, at(2, 30))
	if n := len(e.u.cron.Entries()); n != 1 {
		t.Errorf("%d scheduled entries, want 1", n)
	}

	// An unusable schedule (settings validation normally rejects it) leaves nothing scheduled.
	e.u.reschedule("not a schedule")
	if n := len(e.u.cron.Entries()); n != 0 || !e.u.Status().NextRun.IsZero() {
		t.Errorf("after an invalid schedule: %d entries, next run %v", n, e.u.Status().NextRun)
	}
}

// setPacks saves the packs, as Settings does.
func (e *uenv) setPacks(packs ...settings.Pack) {
	e.t.Helper()
	s := e.st.Get()
	s.Packs = packs
	if err := e.st.Update(e.t.Context(), s); err != nil {
		e.t.Fatal(err)
	}
}

// start starts the updater, and stops it before the test's database closes.
func (e *uenv) start() {
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(func() {
		cancel()
		e.u.Wait()
	})
	e.u.Start(ctx)
}

func (e *uenv) runs() []store.Run {
	e.t.Helper()
	runs, err := e.db.Runs(e.t.Context(), 10)
	if err != nil {
		e.t.Fatal(err)
	}
	return runs
}

// A restart picks up an interrupted download where it stopped, without
// waiting for the schedule.
func TestStartResumesAnInterruptedDownload(t *testing.T) {
	const file = "p_maxi_2026-03.zim"
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.publish(file)
	e.stallFile, e.stall = file, make(chan struct{})
	defer close(e.stall)
	ctx, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	e.u.Start(ctx)
	waitUntil(t, "the download to stall", func() bool { return e.stalled.Load() && e.u.downloading(file) })
	waitUntil(t, "half the file", func() bool {
		fi, err := os.Stat(filepath.Join(e.incoming, file+".part"))
		return err == nil && fi.Size() == int64(len(e.files[file])/2)
	})
	shutdown()
	e.u.Wait()

	// The mirror stalls any request from the start of the file, so this
	// finishes only by resuming.
	e.u = New(e.u.cfg)
	e.start()
	waitUntil(t, "the download to finish", func() bool { return slices.Equal(e.lib.files(), []string{file}) })
	e.u.Wait()
	runs := e.runs()
	if len(runs) != 2 || runs[0].Trigger != "startup" || runs[0].Status != "ok" || runs[1].Status != "interrupted" {
		t.Errorf("runs = %+v, want an interrupted run, then a finished one", runs)
	}
}

func TestStartWithoutPacksRunsNothing(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	e.start()
	e.u.Wait()
	if runs := e.runs(); len(runs) != 0 {
		t.Errorf("runs = %+v", runs)
	}
}

func TestAddingAPackDownloadsIt(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	e.publish("p_maxi_2026-03.zim")
	e.start()

	e.setPacks(pack("p", "maxi"))
	e.u.Wait()
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2026-03.zim"}) {
		t.Fatalf("library = %v, want the added pack", got)
	}

	// Other changes, and removing a pack, wait for the schedule.
	s := e.st.Get()
	s.Keep = 3
	if err := e.st.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	e.setPacks()
	e.u.Wait()
	if runs := e.runs(); len(runs) != 1 || runs[0].Trigger != "pack added" {
		t.Errorf("runs = %+v, want only the one for the added pack", runs)
	}
}

// The run in progress takes the pack on, rather than a second run that would
// restart a download the admin cancelled in the first.
func TestAddingAPackDuringARun(t *testing.T) {
	e := newUEnv(t, withPacks(1, pack("p", "maxi")))
	e.publish("p_maxi_2026-03.zim")
	e.publish("q_maxi_2026-03.zim")
	e.stallFile, e.stall = "p_maxi_2026-03.zim", make(chan struct{})
	defer close(e.stall)
	e.start()
	waitUntil(t, "the download to stall", func() bool { return e.stalled.Load() && e.u.downloading("p_maxi_2026-03.zim") })

	e.setPacks(pack("p", "maxi"), pack("q", "maxi"))
	waitUntil(t, "the new pack to install while the first is stalled", func() bool {
		return slices.Contains(e.lib.files(), "q_maxi_2026-03.zim")
	})
	if err := e.u.Cancel("p_maxi_2026-03.zim"); err != nil {
		t.Fatal(err)
	}
	e.u.Wait()
	runs := e.runs()
	if len(runs) != 1 {
		t.Fatalf("%d runs, want 1", len(runs))
	}
	var detail struct{ Packs []PackResult }
	if err := json.Unmarshal([]byte(runs[0].Detail), &detail); err != nil {
		t.Fatal(err)
	}
	if res := detail.Packs; len(res) != 2 || res[0].Outcome != "cancelled" || res[1].Outcome != "installed" {
		t.Errorf("results = %+v", res)
	}
}

// A pack added while something else holds the updater, such as deleting a
// version, is downloaded once that's done.
func TestAddingAPackWhileBusy(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	e.publish("p_maxi_2026-03.zim")
	e.start()
	e.u.running.Store(true)
	e.setPacks(pack("p", "maxi"))
	e.u.release()
	e.u.Wait()
	if got := e.lib.files(); !slices.Equal(got, []string{"p_maxi_2026-03.zim"}) {
		t.Errorf("library = %v, want the added pack", got)
	}
}

// A run that fails before it starts isn't retried until the schedule.
func TestAddingAPackWhileAnotherProcessUpdates(t *testing.T) {
	e := newUEnv(t, withPacks(1))
	e.start()
	unlock, err := lockFile(filepath.Join(e.u.cfg.DataDir, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	e.setPacks(pack("p", "maxi"))
	e.u.Wait()
	if e.u.running.Load() || len(e.runs()) != 0 {
		t.Errorf("running %v, runs %+v", e.u.running.Load(), e.runs())
	}
}
