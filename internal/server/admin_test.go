// SPDX-License-Identifier: MIT

package server

import (
	"bufio"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/updater"
)

func adminEnv(t *testing.T) (*env, *browser) {
	t.Helper()
	e := newEnv(t)
	adm := e.browser()
	signedIn(t, adm.login(e.admin(t), ""), "/")
	return e, adm
}

func lastAudit(t *testing.T, e *env) string {
	t.Helper()
	log, err := e.db.AuditLog(t.Context(), 1)
	if err != nil || len(log) == 0 {
		t.Fatalf("audit = %v, %v", log, err)
	}
	return log[0].Action + " " + log[0].Detail + " by " + log[0].User
}

func TestAdminStatusVersions(t *testing.T) {
	_, adm := adminEnv(t)
	_ = adm.send("PUT", "/api/admin/settings", `{"packs":[{"name":"wiki_en_all","flavour":"maxi"}]}`)
	_ = adm.write("POST", "/api/admin/versions/"+older+".zim/pin")
	st := adm.do("GET", "/api/admin/status").json(t)
	versions := st["versions"].([]any)
	if len(versions) != 2 {
		t.Fatalf("versions = %v", versions)
	}
	first, second := versions[0].(map[string]any), versions[1].(map[string]any)
	if first["version"] != newest || first["pack"] != pack || first["latest"] != true || first["primary"] != true || first["index"] != "ready" ||
		first["configured"] != true || first["pinned"] != false {
		t.Errorf("newest = %v", first)
	}
	if second["file"] != older+".zim" || second["pinned"] != true || second["latest"] != false {
		t.Errorf("older = %v", second)
	}
	if d := st["disk"].(map[string]any); d["free_bytes"] == nil || d["total_bytes"] == nil {
		t.Errorf("disk = %v", d)
	}
	if runs, ok := st["runs"].([]any); !ok || len(runs) != 0 {
		t.Errorf("runs before the first run = %#v, want []", st["runs"])
	}
	if u := st["users"].(map[string]any); u["users"] != 1.0 {
		t.Errorf("users = %v", u)
	}
}

func TestAdminLibraryScan(t *testing.T) {
	e, adm := adminEnv(t)
	r := adm.write("POST", "/api/admin/library/scan")
	want := `{"added":["mine.zim"],"removed":[],"replaced":[],"skipped":[{"file":"junk.zim","reason":"It’s junk."}]}`
	if r.Code != 200 || strings.TrimSpace(r.Body.String()) != want {
		t.Errorf("scan = %d %s, want %s", r.Code, r.Body, want)
	}
	if got := lastAudit(t, e); got != `library.scan {"added":["mine.zim"],"removed":[],"replaced":[]} by Ada` {
		t.Errorf("audit = %s", got)
	}
	e.upd.errs = map[string]error{"scan zim": updater.ErrLibraryBusy}
	if r := adm.write("POST", "/api/admin/library/scan"); r.Code != http.StatusConflict {
		t.Errorf("busy = %d %s", r.Code, r.Body)
	}
}

func TestAdminVersionsAndDownloads(t *testing.T) {
	e, adm := adminEnv(t)
	file := older + ".zim"

	if r := adm.write("POST", "/api/admin/versions/"+file+"/pin"); r.Code != 200 || r.json(t)["pinned"] != true {
		t.Errorf("pin = %d %s", r.Code, r.Body)
	}
	if got := lastAudit(t, e); got != `version.pin {"file":"`+file+`"} by Ada` {
		t.Errorf("audit = %s", got)
	}
	if pins, _ := e.db.Pins(t.Context()); !pins[file] {
		t.Error("not pinned")
	}
	if r := adm.write("POST", "/api/admin/versions/"+file+"/unpin"); r.Code != 200 {
		t.Errorf("unpin = %d", r.Code)
	}
	e.upd.errs = map[string]error{"pin nope.zim": updater.ErrNotInstalled}
	if r := adm.write("POST", "/api/admin/versions/nope.zim/pin"); r.Code != http.StatusNotFound {
		t.Errorf("pin unknown = %d", r.Code)
	}

	e.upd.errs = map[string]error{"delete " + newest + ".zim": updater.ErrNewest, "pause other.zim": updater.ErrNoDownload}
	if r := adm.write("DELETE", "/api/admin/versions/"+newest+".zim"); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "newest") {
		t.Errorf("delete newest = %d %s", r.Code, r.Body)
	}
	if r := adm.write("DELETE", "/api/admin/versions/"+file); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d %s", r.Code, r.Body)
	}
	if got := lastAudit(t, e); !strings.HasPrefix(got, "version.delete") {
		t.Errorf("audit = %s", got)
	}

	for _, action := range []string{"pause", "resume", "cancel"} {
		if r := adm.write("POST", "/api/admin/downloads/x.zim/"+action); r.Code != 200 {
			t.Errorf("%s = %d %s", action, r.Code, r.Body)
		}
	}
	if r := adm.write("POST", "/api/admin/downloads/other.zim/pause"); r.Code != http.StatusConflict {
		t.Errorf("pause another file = %d", r.Code)
	}
	if r := adm.write("POST", "/api/admin/downloads/x.zim/explode"); r.Code != http.StatusNotFound {
		t.Errorf("unknown action = %d", r.Code)
	}
	if got := strings.Join(e.upd.calls, ","); got != "pin "+file+",unpin "+file+",delete "+file+",pause x.zim,resume x.zim,cancel x.zim" {
		t.Errorf("updater calls = %s", got)
	}

	if r := adm.write("POST", "/api/admin/index/"+newest+".zim/rebuild"); r.Code != http.StatusAccepted {
		t.Errorf("rebuild = %d", r.Code)
	}
	waitFor(t, "the rebuild", func() bool {
		e.lib.mu.Lock()
		defer e.lib.mu.Unlock()
		return len(e.lib.rebuilds) == 1 && e.lib.rebuilds[0] == newest+".zim"
	})
}

func TestAdminLogsAuditNotify(t *testing.T) {
	e, adm := adminEnv(t)
	log := slogFor(e)
	log.Info("library reconciled", "added", 2)
	log.Warn("download interrupted; retrying", "err", "EOF")
	log.Info("request", "path", "/") // per-request lines aren't kept
	recs := adm.do("GET", "/api/admin/logs").json(t)["records"].([]any)
	if len(recs) != 2 || recs[0].(map[string]any)["msg"] != "library reconciled" || recs[1].(map[string]any)["attrs"].(map[string]any)["err"] != "EOF" {
		t.Errorf("logs = %v", recs)
	}
	if recs := adm.do("GET", "/api/admin/logs?level=warn").json(t)["records"].([]any); len(recs) != 1 {
		t.Errorf("warn logs = %v", recs)
	}
	if r := adm.do("GET", "/api/admin/logs?level=loud"); r.Code != http.StatusBadRequest {
		t.Errorf("bad level = %d", r.Code)
	}

	if r := adm.write("POST", "/api/admin/notify/test"); r.Code != 200 {
		t.Errorf("notify test = %d", r.Code)
	}
	entries := adm.do("GET", "/api/admin/audit").json(t)["entries"].([]any)
	if a := entries[0].(map[string]any); a["action"] != "notify.test" || a["user"] != "Ada" || a["detail"].(map[string]any)["channels"] != 0.0 {
		t.Errorf("audit = %v", entries)
	}
}

// Settings bodies are decoded like every other API's: unknown fields are a
// 400, an oversized body a 413.
func TestAdminSettingsBodies(t *testing.T) {
	_, adm := adminEnv(t)
	if r := adm.send("PUT", "/api/admin/settings", `{"nope":1}`); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "unknown field") {
		t.Errorf("unknown field = %d %s", r.Code, r.Body)
	}
	big := `{"catalog":"` + strings.Repeat("x", 70<<10) + `"}`
	if r := adm.send("PUT", "/api/admin/settings", big); r.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body = %d %s, want 413", r.Code, r.Body)
	}
}

func TestAdminCatalog(t *testing.T) {
	_, adm := adminEnv(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := map[string]string{"/catalog/v2/entries": "opds-browse.xml", "/catalog/v2/languages": "opds-languages.xml",
			"/catalog/v2/categories": "opds-categories.xml"}[r.URL.Path]
		http.ServeFile(w, r, "../opds/testdata/"+file)
	}))
	defer upstream.Close()
	if r := adm.send("PUT", "/api/admin/settings", `{"catalog":"`+upstream.URL+`/catalog/v2/entries"}`); r.Code != 200 {
		t.Fatalf("set catalog = %d %s", r.Code, r.Body)
	}
	page := adm.do("GET", "/api/admin/catalog?q=knots&lang=eng").json(t)
	if page["total"] != 2.0 || page["entries"].([]any)[0].(map[string]any)["name"] != "wikipedia_en_knots" {
		t.Errorf("catalog = %v", page)
	}
	f := adm.do("GET", "/api/admin/catalog/facets").json(t)
	if len(f["languages"].([]any)) != 3 || len(f["categories"].([]any)) != 19 {
		t.Errorf("facets = %v", f)
	}
	upstream.Close()
	if r := adm.do("GET", "/api/admin/catalog?q=x"); r.Code != http.StatusBadGateway {
		t.Errorf("catalog down = %d", r.Code)
	}
}

// The event stream works through the full middleware stack: it isn't cut by
// the write deadline, and events arrive as they're published.
func TestAdminEvents(t *testing.T) {
	e, adm := adminEnv(t)
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/admin/events", nil)
	for name, v := range adm.jar {
		req.AddCookie(&http.Cookie{Name: name, Value: v})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("events = %d %v", resp.StatusCode, resp.Header)
	}
	lines := bufio.NewScanner(resp.Body)
	next := func() string {
		got := make(chan string, 1)
		go func() {
			var b strings.Builder
			for lines.Scan() && lines.Text() != "" {
				b.WriteString(lines.Text() + "\n")
			}
			got <- b.String()
		}()
		select {
		case s := <-got:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
			return ""
		}
	}
	if got := next(); got != "retry: 1000\n: connected\n" {
		t.Errorf("first = %q", got)
	}
	e.hub.Publish("run", map[string]int{"n": 1})
	if got := next(); !strings.HasSuffix(got, "event: run\ndata: {\"n\":1}\n") {
		t.Errorf("event = %q", got)
	}
	slogFor(e).Info("download verified")
	if got := next(); !strings.Contains(got, "event: log\n") || !strings.Contains(got, `"msg":"download verified"`) {
		t.Errorf("log event = %q", got)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// slogFor is a logger whose records reach the env's log buffer, as the
// server's logger does in production.
func slogFor(e *env) *slog.Logger {
	//nolint:sloglint // DiscardHandler enables no level, so the log buffer it feeds would see nothing
	return slog.New(e.logs.Wrap(slog.NewTextHandler(io.Discard, nil)))
}

// An open Settings tab stops receiving events once its session is gone.
func TestAdminEventsEndWhenSignedOut(t *testing.T) {
	e, adm := adminEnv(t)
	e.hub.PingEvery = 20 * time.Millisecond
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/admin/events", nil)
	for name, v := range adm.jar {
		req.AddCookie(&http.Cookie{Name: name, Value: v})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		close(ended)
	}()
	select {
	case <-ended:
		t.Fatal("ended while signed in")
	case <-time.After(150 * time.Millisecond):
	}
	if r := adm.write("POST", "/api/admin/sessions/revoke-all"); r.Code != 200 {
		t.Fatalf("revoke all = %d", r.Code)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived the session")
	}
}
