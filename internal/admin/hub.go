// SPDX-License-Identifier: MIT

package admin

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event is one server-sent event.
type Event struct {
	ID   uint64
	Type string
	Data json.RawMessage
}

const (
	ringSize  = 256
	subBuffer = 64

	writeWithin = 30 * time.Second
)

// Hub fans events out to Settings pages over SSE. A ring buffer of recent
// events lets a reconnecting client catch up from its Last-Event-ID.
type Hub struct {
	// MaxAge ends every stream after a while, so the browser reconnects
	// through the admin guard; replay covers the gap. Default 2 minutes.
	MaxAge time.Duration
	// PingEvery is how often idle streams get a comment (and the session
	// recheck). Default 15 s.
	PingEvery time.Duration

	done      chan struct{} // closed by Close: every stream ends
	closeOnce sync.Once

	boot string // event IDs are boot-n, so IDs from before a restart are recognized
	mu   sync.Mutex
	next uint64
	ring []Event
	subs map[chan Event]struct{}
}

func NewHub() *Hub {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return &Hub{subs: map[chan Event]struct{}{}, boot: hex.EncodeToString(b), MaxAge: 2 * time.Minute, PingEvery: 15 * time.Second,
		done: make(chan struct{})}
}

// Close ends every open stream, for server shutdown (http.Server.RegisterOnShutdown):
// streams never go idle, so Shutdown would otherwise wait for its timeout.
func (h *Hub) Close() { h.closeOnce.Do(func() { close(h.done) }) }

// lastID parses a Last-Event-ID; ok is false for an ID from another boot
// or one this hub never issued.
func (h *Hub) lastID(v string) (uint64, bool) {
	boot, n, found := strings.Cut(v, "-")
	id, err := strconv.ParseUint(n, 10, 64)
	if !found || err != nil || boot != h.boot {
		return 0, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return id, id <= h.next
}

// Publish sends v, as JSON, to every subscriber. A subscriber too slow to
// keep up is dropped; it reconnects and replays from the ring.
func (h *Hub) Publish(typ string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	ev := Event{ID: h.next, Type: typ, Data: data}
	h.ring = append(h.ring, ev)
	if len(h.ring) > ringSize {
		h.ring = h.ring[len(h.ring)-ringSize:]
	}
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// subscribe returns the events after lastID still in the ring, whether that
// covers everything since lastID, and a channel for new events.
func (h *Hub) subscribe(lastID uint64) ([]Event, bool, chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var replay []Event
	complete := lastID == 0 || lastID == h.next || (len(h.ring) > 0 && h.ring[0].ID <= lastID+1)
	if lastID > 0 {
		for _, ev := range h.ring {
			if ev.ID > lastID {
				replay = append(replay, ev)
			}
		}
	}
	ch := make(chan Event, subBuffer)
	h.subs[ch] = struct{}{}
	return replay, complete, ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Stream serves the event stream. It works through buffering proxies: no
// gzip, X-Accel-Buffering: no, a flush after every event and a ping every
// 15 s. When it can't replay everything since Last-Event-ID (too old, or
// from before a restart), it sends "reset" so the client refetches the
// status. allowed, when not nil, rechecks the request's session at every
// ping; streams end when it says no, after MaxAge, or when the hub closes.
func (h *Hub) Stream(allowed func(*http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serve(w, r, allowed) })
}

func (h *Hub) serve(w http.ResponseWriter, r *http.Request, allowed func(*http.Request) bool) {
	rc := http.NewResponseController(w)
	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-cache, no-transform")
	hdr.Set("X-Accel-Buffering", "no")
	var last uint64
	known := true
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		last, known = h.lastID(v)
	}
	replay, complete, ch, cancel := h.subscribe(last)
	defer cancel()
	complete = complete && known

	write := func(ev *Event, comment string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(writeWithin))
		var err error
		if ev != nil {
			_, err = fmt.Fprintf(w, "id: %s-%d\nevent: %s\ndata: %s\n\n", h.boot, ev.ID, ev.Type, ev.Data)
		} else {
			_, err = fmt.Fprintf(w, ": %s\n\n", comment)
		}
		return err == nil && rc.Flush() == nil
	}
	w.WriteHeader(http.StatusOK)
	// Reconnect soon after the server ends the stream (MaxAge).
	if _, err := fmt.Fprint(w, "retry: 1000\n"); err != nil || !write(nil, "connected") {
		return
	}
	if !complete {
		if !write(&Event{ID: last, Type: "reset", Data: json.RawMessage("{}")}, "") {
			return
		}
	}
	for i := range replay {
		if !write(&replay[i], "") {
			return
		}
	}
	ping := time.NewTicker(h.PingEvery)
	defer ping.Stop()
	maxAge := time.NewTimer(h.MaxAge)
	defer maxAge.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.done:
			return
		case <-maxAge.C:
			return
		case ev, ok := <-ch:
			if !ok || !write(&ev, "") {
				return // dropped for being slow: the client reconnects
			}
		case <-ping.C:
			if allowed != nil && !allowed(r) {
				return // signed out, or no longer a fresh admin: the reconnect hits the guard
			}
			if !write(nil, "ping") {
				return
			}
		}
	}
}
