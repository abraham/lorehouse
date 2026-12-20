// SPDX-License-Identifier: MIT

// Package httpjson reads and writes the JSON bodies of Lorehouse's APIs and
// turns errors into responses, so every API answers the same way: errors are
// {"error": "message"} and never cached.
package httpjson

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
)

// Write sends v as JSON with the status. Cache-Control defaults to no-store,
// and a value set earlier is kept: a content handler's max-age, or the
// "private, no-store" the auth guard sets on signed-in APIs. Errors (status
// 400 and up) are never cacheable, whatever was set.
func Write(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if cc := h.Get("Cache-Control"); cc == "" || status >= 400 && !strings.Contains(cc, "no-store") {
		h.Set("Cache-Control", "no-store")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError sends {"error": msg} with the status.
func WriteError(w http.ResponseWriter, status int, msg string) {
	Write(w, status, map[string]string{"error": msg})
}

// Error is an error the client sees: Fail answers it with its Status and
// {"error": Msg}.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

// Errorf returns an *Error with the status and a formatted message.
func Errorf(status int, format string, args ...any) error {
	return &Error{Status: status, Msg: fmt.Sprintf(format, args...)}
}

// Decode reads the request body as JSON into v, rejecting unknown fields.
// A malformed body is a 400 *Error. A body over the limit set with
// http.MaxBytesReader is returned as the *http.MaxBytesError, which Fail
// answers with 413.
func Decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return err
		}
		return Errorf(http.StatusBadRequest, "invalid JSON: %v", err)
	}
	return nil
}

// Fail answers err: an *Error with its own status and message, a body over
// its size limit with 413, and anything else with a 500 that's logged. When
// the client has gone away there's no one to answer, and nothing is sent.
func Fail(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	if e, ok := errors.AsType[*Error](err); ok {
		WriteError(w, e.Status, e.Msg)
		return
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		WriteError(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	WriteError(w, http.StatusInternalServerError, "internal")
}

// Routes serves mux, answering in JSON where ServeMux would answer in plain
// text: 404 for a path it has no route for, and 405 (with Allow) for a known
// path with the wrong method. Don't register a catch-all pattern in mux; it
// would take wrong-method requests too, and answer them 404.
func Routes(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" { // a route, or a redirect to one
			mux.ServeHTTP(w, r)
			return
		}
		c := &statusOnly{header: http.Header{}}
		h.ServeHTTP(c, r)
		if c.status == http.StatusMethodNotAllowed {
			w.Header().Set("Allow", c.header.Get("Allow"))
			WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		WriteError(w, http.StatusNotFound, "not found")
	})
}

// statusOnly records the status and headers of ServeMux's own error
// handlers, dropping their plain-text bodies.
type statusOnly struct {
	header http.Header
	status int
}

func (s *statusOnly) Header() http.Header         { return s.header }
func (s *statusOnly) Write(b []byte) (int, error) { return len(b), nil }
func (s *statusOnly) WriteHeader(code int)        { s.status = code }
