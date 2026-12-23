// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"slices"

	"github.com/abraham/lorehouse/internal/settings"
	"github.com/robfig/cron/v3"
)

// Start updates the packs now, which resumes a download the last shutdown
// interrupted, and then on the schedule from settings until ctx ends. It
// reschedules when settings change and updates at once when a pack is added.
func (u *Updater) Start(ctx context.Context) {
	u.mu.Lock()
	u.base = ctx
	u.cron = cron.New()
	u.packs = u.cfg.Settings.Get().Packs
	u.mu.Unlock()
	u.restoreLastRun(ctx)
	u.reschedule(u.cfg.Settings.Get().Schedule)
	u.cfg.Settings.OnChange(func(s settings.Settings) {
		u.reschedule(s.Schedule)
		u.packsChanged(s.Packs)
	})
	u.cron.Start()
	if len(u.cfg.Settings.Get().Packs) > 0 {
		_ = u.Trigger("startup") // busy only if the schedule just fired
	}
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

// packsChanged gets added packs downloaded without waiting for the schedule:
// by the run in progress, or else by a new one.
func (u *Updater) packsChanged(packs []settings.Pack) {
	u.mu.Lock()
	added := slices.ContainsFunc(packs, func(p settings.Pack) bool { return !slices.Contains(u.packs, p) })
	u.packs = packs
	u.mu.Unlock()
	if added {
		u.added.Store(true)
		select {
		case u.wake <- struct{}{}:
		default:
		}
		_ = u.Trigger("pack added") // when busy, the run in progress or release sees to it
	}
}

// release ends a claim on running. A pack added too late for the run that
// held it, or while a version was being deleted, starts another run.
func (u *Updater) release() {
	u.running.Store(false)
	u.mu.Lock()
	ctx := u.base
	u.mu.Unlock()
	if u.added.Load() && ctx.Err() == nil {
		_ = u.Trigger("pack added") // when busy, whoever claimed it releases it too
	}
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
		defer u.release()
		if _, err := u.run(ctx, trigger); err != nil {
			u.cfg.Log.Error("update run failed", "err", err)
		}
	}()
	return nil
}

// Wait blocks until background runs have stopped, so an interrupted download
// has written its checkpoint before the process exits.
func (u *Updater) Wait() { u.wg.Wait() }
