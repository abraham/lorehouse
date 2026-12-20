// SPDX-License-Identifier: MIT

package updater

import (
	"context"

	"github.com/abraham/lorehouse/internal/settings"
	"github.com/robfig/cron/v3"
)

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
