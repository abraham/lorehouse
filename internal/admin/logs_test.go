// SPDX-License-Identifier: MIT

package admin

import (
	"errors"
	"io"
	"log/slog"
	"strconv"
	"testing"
)

func newTestLogger(b *LogBuffer) *slog.Logger {
	//nolint:sloglint // DiscardHandler enables no level, so the log buffer it feeds would see nothing
	return slog.New(b.Wrap(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug})))
}

func TestLogBufferKeepsInfoAndAbove(t *testing.T) {
	b := NewLogBuffer(nil)
	log := newTestLogger(b)
	log.Debug("noise")
	log.Info("request", "path", "/") // per-request lines would flush everything else out
	log.Info("started")
	log.Warn("disk low")
	log.Error("failed", "err", errors.New("boom"))

	if got := b.Records(slog.LevelInfo); len(got) != 3 || got[0].Msg != "started" || got[2].Msg != "failed" {
		t.Fatalf("records = %+v", got)
	}
	if got := b.Records(slog.LevelWarn); len(got) != 2 || got[0].Level != "WARN" {
		t.Errorf("warn and up = %+v", got)
	}
	if got := b.Records(slog.LevelError)[0].Attrs["err"]; got != "boom" {
		t.Errorf("an error attr is kept as its message, got %#v", got)
	}
}

// Attributes keep the groups that were open when they were added.
func TestLogBufferAttrsAndGroups(t *testing.T) {
	b := NewLogBuffer(nil)
	newTestLogger(b).With("component", "updater").WithGroup("dl").With("file", "a.zim").Info("progress", "done", 5)
	got := b.Records(slog.LevelInfo)[0].Attrs
	want := map[string]any{"component": "updater", "dl.file": "a.zim", "dl.done": int64(5)}
	if len(got) != len(want) {
		t.Fatalf("attrs = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("attrs[%q] = %#v, want %#v (all: %v)", k, got[k], v, got)
		}
	}
}

func TestLogBufferKeepsTheNewest(t *testing.T) {
	b := NewLogBuffer(nil)
	log := newTestLogger(b)
	for i := range 2*logRingSize + 5 {
		log.Info(strconv.Itoa(i))
	}
	got := b.Records(slog.LevelInfo)
	if len(got) != logRingSize || got[0].Msg != strconv.Itoa(logRingSize+5) || got[len(got)-1].Msg != strconv.Itoa(2*logRingSize+4) {
		t.Errorf("kept %d records, %s to %s", len(got), got[0].Msg, got[len(got)-1].Msg)
	}
	if len(b.ring) > 2*logRingSize {
		t.Errorf("ring holds %d records, want at most %d", len(b.ring), 2*logRingSize)
	}
}

func TestLogBufferStreamsToTheHub(t *testing.T) {
	h := NewHub()
	b := NewLogBuffer(h)
	_, _, ch, cancel := h.subscribe(0)
	defer cancel()
	newTestLogger(b).Info("hello")
	if ev := <-ch; ev.Type != "log" {
		t.Errorf("event %q, want log", ev.Type)
	}
}
