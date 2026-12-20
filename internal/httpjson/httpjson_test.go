// SPDX-License-Identifier: MIT

package httpjson

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteCacheControl(t *testing.T) {
	for _, tc := range []struct {
		name, preset string
		status       int
		want         string
	}{
		{"defaults to no-store", "", 200, "no-store"},
		{"keeps the handler's policy", "public, max-age=60", 200, "public, max-age=60"},
		{"errors are never cached", "public, max-age=60", 404, "no-store"},
		{"private errors stay private", "private, no-store", 404, "private, no-store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			if tc.preset != "" {
				w.Header().Set("Cache-Control", tc.preset)
			}
			Write(w, tc.status, map[string]int{"n": 1})
			if got := w.Header().Get("Cache-Control"); got != tc.want {
				t.Errorf("Cache-Control = %q, want %q", got, tc.want)
			}
			if w.Code != tc.status || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != "{\"n\":1}\n" {
				t.Errorf("%d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body)
			}
		})
	}
}

func TestDecode(t *testing.T) {
	var v struct{ A int }
	if err := Decode(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1}`)), &v); err != nil || v.A != 1 {
		t.Fatalf("Decode = %v, %+v", err, v)
	}
	for body, want := range map[string]string{`{"b":1}`: "unknown field", `{`: "invalid JSON"} {
		err := Decode(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), &v)
		if e, ok := errors.AsType[*Error](err); !ok || e.Status != http.StatusBadRequest || !strings.Contains(e.Msg, want) {
			t.Errorf("Decode(%s) = %v, want a 400 mentioning %q", body, err, want)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":"`+strings.Repeat("x", 100)+`"}`))
	r.Body = http.MaxBytesReader(w, r.Body, 10)
	if _, ok := errors.AsType[*http.MaxBytesError](Decode(r, &v)); !ok {
		t.Error("an oversized body must stay a MaxBytesError, for a 413")
	}
}

func TestFail(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	for _, tc := range []struct {
		name   string
		err    error
		status int
		body   string
	}{
		{"client error", Errorf(http.StatusNotFound, "no book %q", "x"), 404, `{"error":"no book \"x\""}`},
		{"wrapped client error", errors.Join(errors.New("ctx"), Errorf(409, "full")), 409, `{"error":"full"}`},
		{"oversized body", &http.MaxBytesError{Limit: 10}, 413, `{"error":"request too large"}`},
		{"anything else", errors.New("disk on fire"), 500, `{"error":"internal"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			w := httptest.NewRecorder()
			Fail(w, httptest.NewRequest(http.MethodGet, "/x", nil), log, tc.err)
			if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != tc.body {
				t.Errorf("%d %s, want %d %s", w.Code, w.Body, tc.status, tc.body)
			}
			if logged := strings.Contains(logs.String(), "disk on fire"); logged != (tc.status == 500) {
				t.Errorf("logged = %v: %s", logged, logs.String())
			}
		})
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	Fail(w, httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx), log, errors.New("broken pipe"))
	if w.Body.Len() != 0 || w.Code != 200 {
		t.Errorf("answered a client that went away: %d %s", w.Code, w.Body)
	}
}
