// SPDX-License-Identifier: MIT

package updater

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/abraham/lorehouse/internal/notify"
	"github.com/abraham/lorehouse/internal/opds"
	"github.com/abraham/lorehouse/internal/settings"
)

// Run updates every configured pack once.
func (u *Updater) Run(ctx context.Context, trigger string) ([]PackResult, error) {
	if !u.running.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	defer u.release()
	return u.run(ctx, trigger)
}

func (u *Updater) run(ctx context.Context, trigger string) ([]PackResult, error) {
	u.added.Store(false) // even if the run fails early, or release would retry it forever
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
	// Pruning needs the pins: find out if they can't be read before downloading anything.
	_, runErr := u.cfg.Store.Pins(ctx)
	if runErr == nil {
		results = u.updatePacks(ctx, s)
		for _, r := range results {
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

func (u *Updater) updatePacks(ctx context.Context, s settings.Settings) []PackResult {
	type completed struct {
		slot, index int
		result      PackResult
	}
	done := make(chan completed, parallelPacks)
	seen := map[settings.Pack]bool{}
	var results []PackResult
	inFlight := 0
	stop := ctx.Done()
	for {
		if ctx.Err() == nil && inFlight < parallelPacks {
			// Clear before reading settings so an addition we miss wakes this run or starts the next.
			u.added.Store(false)
			for _, pack := range u.cfg.Settings.Get().Packs {
				if seen[pack] {
					continue
				}
				seen[pack] = true
				p := &packUpdate{u: u, status: PackStatus{Pack: pack.String(), Phase: "catalog"}, finished: make(chan struct{})}
				u.mu.Lock()
				slot := slices.Index(u.active[:], nil)
				u.active[slot] = p
				u.mu.Unlock()
				index := len(results)
				results = append(results, PackResult{})
				inFlight++
				go func() {
					done <- completed{slot, index, p.updatePack(ctx, s, pack)}
				}()
				if inFlight == parallelPacks {
					break
				}
			}
		}
		if inFlight == 0 {
			return results
		}
		select {
		case r := <-done:
			u.mu.Lock()
			close(u.active[r.slot].finished)
			u.active[r.slot] = nil
			u.mu.Unlock()
			results[r.index] = r.result
			inFlight--
		case <-u.wake:
		case <-stop:
			stop = nil // drain every worker before finishing the run
		}
	}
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

// errorSummary has a line for each pack that failed or was skipped.
func errorSummary(rs []PackResult) string {
	var errs []string
	for _, r := range rs {
		if r.Error != "" {
			errs = append(errs, r.Pack+": "+r.Error)
		}
	}
	return strings.Join(errs, "\n")
}

func (p *packUpdate) updatePack(ctx context.Context, s settings.Settings, pack settings.Pack) (res PackResult) {
	u := p.u
	res = PackResult{Pack: pack.String()}
	log := u.cfg.Log.With("pack", pack.String())
	fail := func(err error) PackResult {
		res.Outcome, res.Error = "failed", err.Error()
		if ctx.Err() != nil {
			log.Info("pack update interrupted", "err", err)
		} else {
			log.Error("pack update failed", "err", err)
			u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.Failure, Title: "Lorehouse update failed",
				Message: fmt.Sprintf("%s: %v", pack, err)})
		}
		return res
	}
	rel, err := opds.FetchRelease(ctx, u.cfg.Client, s.Catalog, pack.Name, pack.Flavour)
	if err != nil {
		return fail(err)
	}
	res.File = rel.File
	if err := p.claimFile(ctx, rel.File); err != nil {
		return fail(err)
	}
	lib, err := u.cfg.Library.Read()
	if err != nil {
		return fail(err)
	}

	current := libraryHas(lib, rel.File)
	final := filepath.Join(u.cfg.ZimDir, rel.File)
	var downloaded int64
	if !current {
		var skip string
		downloaded, skip, err = p.prepare(ctx, s, rel, final, log)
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
	}

	u.libraryMu.Lock()
	defer u.libraryMu.Unlock()
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	res.Outcome = "current"
	if !current {
		if err := p.register(ctx, rel, final, log); err != nil {
			return fail(err)
		}
		res.Outcome, res.Bytes = "installed", downloaded
		u.cfg.Notifier.Send(ctx, notify.Event{Kind: notify.NewVersion, Title: "New version installed",
			Message: fmt.Sprintf("%s: %s is ready", pack, rel.File)})
	}

	// The newest catalog version is registered, so older ones can go.
	pruned, err := p.prune(ctx, s, rel, log)
	res.Pruned = pruned
	if err != nil {
		return fail(fmt.Errorf("pruning: %w", err))
	}
	return res
}

// claimFile prevents two catalog entries for the same file from sharing a partial download.
func (p *packUpdate) claimFile(ctx context.Context, file string) error {
	u := p.u
	for {
		u.mu.Lock()
		var wait <-chan struct{}
		for _, other := range u.active {
			if other != nil && other != p && other.status.File == file {
				wait = other.finished
				break
			}
		}
		if wait == nil {
			p.status.File = file
			u.mu.Unlock()
			return nil
		}
		u.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
