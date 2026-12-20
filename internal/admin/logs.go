// SPDX-License-Identifier: MIT

package admin

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// LogRecord is one log line kept for Settings → Logs.
type LogRecord struct {
	Time  time.Time      `json:"time"`
	Level string         `json:"level"`
	Msg   string         `json:"msg"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

const logRingSize = 1000

// LogBuffer keeps the most recent log records at info level and above
// (except per-request lines) and streams them to the hub.
type LogBuffer struct {
	mu   sync.Mutex
	ring []LogRecord
	hub  *Hub
}

func NewLogBuffer(hub *Hub) *LogBuffer { return &LogBuffer{hub: hub} }

// Records returns the kept records at level or above, oldest first.
func (b *LogBuffer) Records(level slog.Level) []LogRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []LogRecord{}
	for _, r := range b.ring[max(0, len(b.ring)-logRingSize):] {
		var l slog.Level
		_ = l.UnmarshalText([]byte(r.Level))
		if l >= level {
			out = append(out, r)
		}
	}
	return out
}

func (b *LogBuffer) add(r LogRecord) {
	b.mu.Lock()
	b.ring = append(b.ring, r)
	// Let the slice grow to twice the size, then keep the newest half: one
	// copy per logRingSize records rather than one per record.
	if len(b.ring) > 2*logRingSize {
		b.ring = slices.Clone(b.ring[len(b.ring)-logRingSize:])
	}
	b.mu.Unlock()
	if b.hub != nil {
		b.hub.Publish("log", r)
	}
}

// Wrap returns a handler that logs through h and also keeps records here.
func (b *LogBuffer) Wrap(h slog.Handler) slog.Handler { return &tee{inner: h, buf: b} }

type tee struct {
	inner  slog.Handler
	buf    *LogBuffer
	attrs  []slog.Attr // from WithAttrs, keys already qualified by the groups open then
	prefix string      // "group.subgroup." for the record's own attrs
}

func (t *tee) Enabled(ctx context.Context, l slog.Level) bool { return t.inner.Enabled(ctx, l) }

func (t *tee) Handle(ctx context.Context, r slog.Record) error {
	err := t.inner.Handle(ctx, r)
	// Per-request lines would flush everything else out of the ring.
	if r.Level >= slog.LevelInfo && r.Message != "request" {
		rec := LogRecord{Time: r.Time, Level: r.Level.String(), Msg: r.Message, Attrs: map[string]any{}}
		add := func(prefix string) func(slog.Attr) bool {
			return func(a slog.Attr) bool {
				if !a.Equal(slog.Attr{}) {
					rec.Attrs[prefix+a.Key] = a.Value.Resolve().Any()
				}
				return true
			}
		}
		for _, a := range t.attrs {
			add("")(a)
		}
		r.Attrs(add(t.prefix))
		for k, v := range rec.Attrs {
			if e, ok := v.(error); ok {
				rec.Attrs[k] = e.Error()
			}
		}
		t.buf.add(rec)
	}
	return err
}

func (t *tee) WithAttrs(as []slog.Attr) slog.Handler {
	c := *t
	c.inner = t.inner.WithAttrs(as)
	c.attrs = slices.Clone(t.attrs)
	for _, a := range as {
		c.attrs = append(c.attrs, slog.Attr{Key: t.prefix + a.Key, Value: a.Value})
	}
	return &c
}

func (t *tee) WithGroup(name string) slog.Handler {
	c := *t
	c.inner = t.inner.WithGroup(name)
	c.prefix = t.prefix + name + "."
	return &c
}
