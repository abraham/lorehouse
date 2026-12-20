// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"testing"
	"time"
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
