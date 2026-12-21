// SPDX-License-Identifier: MIT

package server

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/abraham/lorehouse/internal/metrics"
	"github.com/abraham/lorehouse/internal/ratelimit"
	"github.com/abraham/lorehouse/internal/realip"
)

// recorder captures the status and size of a response. It forwards Flush and
// exposes Unwrap so http.ResponseController reaches the real writer.
type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func recoverMiddleware(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler { //nolint:errorlint // sentinel compared by identity, as net/http does
					panic(v)
				}
				log.Error("panic", "path", r.URL.Path, "panic", v, "stack", string(debug.Stack()))
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type groupKey struct{}

// logMiddleware logs one line per request and records metrics. The query
// string is never logged, since it carries what people search for. The
// route that serves the request names its group (see router.handle); a
// response the mux makes itself, such as a redirect to a clean path, is
// "unrouted".
func logMiddleware(next http.Handler, log *slog.Logger, m *metrics.Metrics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w}
		g := groupUnrouted
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), groupKey{}, &g)))
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		d := time.Since(start)
		if m != nil {
			m.ObserveRequest(g, rec.status, d)
		}
		level := slog.LevelInfo
		if g == groupHealth {
			level = slog.LevelDebug
		}
		log.Log(r.Context(), level, "request",
			"method", r.Method, "path", r.URL.Path, "status", rec.status, "bytes", rec.bytes,
			"ms", float64(d.Microseconds())/1000, "ip", realip.FromContext(r.Context()).String(), "group", g)
	})
}

// defaultCSP applies to every response that doesn't set its own (health,
// JSON errors, 404s). The SPA and the kiwix proxy replace it.
const defaultCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'"

// permissionsPolicy turns off device APIs that neither the app nor ZIM pages use.
const permissionsPolicy = "accelerometer=(), camera=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), payment=(), usb=()"

// maxBody caps every request body. Handlers that read one set tighter limits;
// this is the backstop for any that don't.
const maxBody = 1 << 20

func bodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		next.ServeHTTP(w, r)
	})
}

func headersMiddleware(next http.Handler, https bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", defaultCSP)
		h.Set("Permissions-Policy", permissionsPolicy)
		// Pages opened from Lorehouse (such as external links in articles) get no handle on its window.
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if https {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// Write deadlines per route group; the server itself has no WriteTimeout so
// large media under /kiwix/raw isn't cut off.
var deadlines = map[string]time.Duration{
	groupKiwixRaw: 30 * time.Minute,
	groupAssets:   5 * time.Minute,
}

const defaultDeadline = time.Minute

// grouped serves h as part of group g: it labels the request's log line and
// metrics, sets the group's write deadline, and applies its per-IP rate
// limit, if it has one.
func grouped(g string, h http.Handler, limits map[string]*ratelimit.IP, m *metrics.Metrics) http.Handler {
	d, ok := deadlines[g]
	if !ok {
		d = defaultDeadline
	}
	l := limits[g]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setGroup(r, g)
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		if l != nil && !allow(w, r, l, g, m) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// limitMiddleware applies the per-IP limit every request counts against,
// whatever it asks for (REQUEST_RATE). Search, suggestions, articles and
// sign-in have tighter limits of their own on top.
func limitMiddleware(next http.Handler, l *ratelimit.IP, m *metrics.Metrics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allow(w, r, l, groupAll, m) {
			setGroup(r, groupAll)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allow takes a request from the client's bucket, or answers 429 with
// Retry-After and counts it against group g.
func allow(w http.ResponseWriter, r *http.Request, l *ratelimit.IP, g string, m *metrics.Metrics) bool {
	ok, wait := l.Allow(realip.FromContext(r.Context()))
	if ok {
		return true
	}
	if m != nil {
		m.RateLimited(g)
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	http.Error(w, "too many requests", http.StatusTooManyRequests)
	return false
}

// setGroup names the request's group for its log line and metrics.
func setGroup(r *http.Request, g string) {
	if slot, ok := r.Context().Value(groupKey{}).(*string); ok {
		*slot = g
	}
}
