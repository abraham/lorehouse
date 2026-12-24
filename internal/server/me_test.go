// SPDX-License-Identifier: MIT

package server

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/abraham/lorehouse/internal/kiwix"
	"github.com/abraham/lorehouse/internal/titleindex"
	"github.com/abraham/lorehouse/internal/zim/zimtest"
)

const (
	pack     = "wiki_en_all_maxi"
	older    = pack + "_2026-07"
	newest   = pack + "_2026-10"
	newestID = "newest"
)

// library is two versions of one pack, each with a title index, so the user
// API can tell which version still has an article.
type library struct {
	zims    []kiwix.ZIM
	catalog *kiwix.Catalog
	indexes map[string]*titleindex.Index

	mu       sync.Mutex
	rebuilds []string
}

func (l *library) Get(name string) *titleindex.Index { return l.indexes[name] }
func (l *library) Building() (string, float64)       { return "", 0 }
func (l *library) Rebuild(zimPath string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rebuilds = append(l.rebuilds, filepath.Base(zimPath))
}

// pin replaces the pinned versions.
func (l *library) pin(versions ...string) {
	pins := map[string]bool{}
	for _, v := range versions {
		pins[v+".zim"] = true
	}
	l.catalog = kiwix.NewCatalog(&kiwix.Library{ZIMs: l.zims}, pins)
}

func testLibrary(t *testing.T) *library {
	t.Helper()
	dir := t.TempDir()
	l := &library{indexes: map[string]*titleindex.Index{}}
	var zims []kiwix.ZIM
	for i, v := range []struct {
		name  string
		paths []string
	}{
		{older, []string{"Kept", "Old_article"}}, // Old_article was removed in the newest version
		{newest, []string{"Kept", "New_article"}},
	} {
		zp, ip := filepath.Join(dir, v.name+".zim"), filepath.Join(dir, v.name+".titles")
		var es []zimtest.Entry
		for _, p := range v.paths {
			es = append(es, zimtest.Entry{Path: p, Title: strings.ReplaceAll(p, "_", " ")})
		}
		zimtest.Write(t, zp, es, zimtest.Options{UUID: [16]byte{byte(i + 1)}})
		if _, err := titleindex.Build(t.Context(), zp, ip, titleindex.BuildOptions{}); err != nil {
			t.Fatal(err)
		}
		x, err := titleindex.Open(ip, zp)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = x.Close() })
		l.indexes[v.name] = x
		zims = append(zims, kiwix.ZIM{ID: v.name, Path: zp, Name: "wiki_en_all", Flavour: "maxi", Language: "eng"})
	}
	l.zims = zims
	l.pin()
	return l
}

func TestBookmarksAndAvailability(t *testing.T) {
	e := newEnv(t)
	a := e.browser()
	signedIn(t, a.login(e.user(t), ""), "/")

	add := func(pack, path, list string, want int) map[string]any {
		t.Helper()
		r := a.send("POST", "/api/me/bookmarks", fmt.Sprintf(`{"pack":%q,"path":%q,"title":"T","list":%q}`, pack, path, list))
		if r.Code != want {
			t.Fatalf("add %s/%s = %d %s", pack, path, r.Code, r.Body)
		}
		return r.json(t)
	}
	kept := add(pack, "Kept", "bookmarks", http.StatusCreated)
	if kept["pack"] != pack || kept["version"] != "2026-10" || kept["availability"] != "current" || kept["url"] != "/wiki/"+pack+"/Kept" {
		t.Errorf("current = %v", kept)
	}
	if again := add(newest, "Kept", "bookmarks", http.StatusOK); again["id"] != kept["id"] {
		t.Errorf("saving again by the dated name made a new bookmark: %v", again)
	}
	fresh := add(pack, "New_article", "bookmarks", http.StatusCreated)
	gone := add(pack, "Vanished", "bookmarks", http.StatusCreated)
	if fresh["availability"] != "current" || gone["availability"] != "missing" {
		t.Errorf("new article = %v, missing = %v", fresh, gone)
	}
	add(older, "Old_article", "bookmarks", http.StatusNotFound) // not the primary edition
	add("nope", "X", "bookmarks", http.StatusNotFound)
	add(pack, "X", "favourites", http.StatusBadRequest)
	if r := a.send("POST", "/api/me/bookmarks", `{"pack":"x","path":"y","extra":1}`); r.Code != http.StatusBadRequest {
		t.Errorf("unknown field = %d", r.Code)
	}

	r := a.do("GET", "/api/me/bookmarks")
	if list := r.json(t)["bookmarks"].([]any); len(list) != 3 || r.Header().Get("Cache-Control") != "private, no-store" {
		t.Errorf("list = %d items, %q", len(list), r.Header().Get("Cache-Control"))
	}
	page := a.do("GET", "/api/me/bookmarks?limit=1&offset=1&sort=oldest").json(t)
	if l := page["bookmarks"].([]any); len(l) != 1 || page["total"] != 3.0 || l[0].(map[string]any)["path"] != "New_article" {
		t.Errorf("page = %v", page)
	}
	if res := a.do("GET", "/api/me/bookmarks?q=zzz").json(t); res["total"] != 0.0 {
		t.Errorf("search = %v", res)
	}
	if r := a.do("GET", "/api/me/bookmarks?sort=random"); r.Code != http.StatusBadRequest {
		t.Errorf("bad sort = %d", r.Code)
	}
	chk := a.do("GET", "/api/me/bookmarks/check?pack="+newest+"&path=Kept").json(t)
	if chk["bookmarks"] == nil || chk["reading"] != nil {
		t.Errorf("check = %v", chk)
	}

	// Bookmarks follow the primary edition: pinning the older version hides
	// what's only in the newer one.
	e.lib.pin(older)
	var avail []string
	for _, b := range a.do("GET", "/api/me/bookmarks?sort=oldest").json(t)["bookmarks"].([]any) {
		b := b.(map[string]any)
		avail = append(avail, fmt.Sprint(b["path"], " ", b["availability"]))
	}
	if got := strings.Join(avail, ", "); got != "Kept current, New_article missing, Vanished missing" {
		t.Errorf("with the older version pinned: %s", got)
	}
	add(newest, "Kept", "bookmarks", http.StatusNotFound)
	e.lib.pin()

	// Reading list: read_at set, cleared and filtered.
	rd := add(pack, "Kept", "reading", http.StatusCreated)
	id := fmt.Sprint(rd["id"])
	if r := a.send("PATCH", "/api/me/bookmarks/"+id, `{"read":true}`).json(t); r["read_at"] == nil {
		t.Errorf("mark read = %v", r)
	}
	if l := a.do("GET", "/api/me/bookmarks?list=reading&read=true").json(t)["bookmarks"].([]any); len(l) != 1 {
		t.Errorf("read filter = %d", len(l))
	}
	if l := a.do("GET", "/api/me/bookmarks?list=reading&read=false").json(t)["bookmarks"].([]any); len(l) != 0 {
		t.Errorf("unread filter = %d", len(l))
	}
	if r := a.send("PATCH", "/api/me/bookmarks/"+id, `{"read":false,"note":"later"}`).json(t); r["read_at"] != nil || r["note"] != "later" {
		t.Errorf("mark unread = %v", r)
	}
	if r := a.write("DELETE", "/api/me/bookmarks/"+id); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
}

func TestUserDataIsolation(t *testing.T) {
	e := newEnv(t)
	a, b := e.browser(), e.browser()
	signedIn(t, a.login(e.user(t), ""), "/")
	other := e.user(t)
	other.Sub, other.SID = "user-2", "sid-2"
	signedIn(t, b.login(other, ""), "/")

	bm := a.send("POST", "/api/me/bookmarks", `{"pack":"`+pack+`","path":"Kept","list":"reading"}`).json(t)
	id := fmt.Sprint(bm["id"])
	if r := a.send("POST", "/api/me/history", `{"pack":"`+pack+`","path":"Kept","title":"Kept"}`); r.Code != http.StatusNoContent {
		t.Fatalf("record = %d", r.Code)
	}
	hid := fmt.Sprint(a.do("GET", "/api/me/history").json(t)["history"].([]any)[0].(map[string]any)["id"])

	for _, tc := range []struct {
		method, target, body string
		want                 int
	}{
		{"PATCH", "/api/me/bookmarks/" + id, `{"note":"mine now"}`, http.StatusNotFound},
		{"PATCH", "/api/me/bookmarks/" + id, `{"read":true}`, http.StatusNotFound},
		{"DELETE", "/api/me/bookmarks/" + id, "", http.StatusNotFound},
		{"DELETE", "/api/me/history/" + hid, "", http.StatusNotFound},
	} {
		if r := b.send(tc.method, tc.target, tc.body); r.Code != tc.want {
			t.Errorf("B %s %s = %d, want %d", tc.method, tc.target, r.Code, tc.want)
		}
	}
	if l := b.do("GET", "/api/me/bookmarks?list=reading").json(t)["bookmarks"].([]any); len(l) != 0 {
		t.Errorf("B sees A's reading list: %v", l)
	}
	if h := b.do("GET", "/api/me/history").json(t)["history"].([]any); len(h) != 0 {
		t.Errorf("B sees A's history: %v", h)
	}
	if r := b.write("DELETE", "/api/me/history"); r.json(t)["deleted"] != 0.0 {
		t.Errorf("B clearing history = %v", r.json(t))
	}
	// A's data is untouched.
	if r := a.do("GET", "/api/me/bookmarks?list=reading").json(t)["bookmarks"].([]any)[0].(map[string]any); r["note"] != "" || r["read_at"] != nil {
		t.Errorf("A's bookmark changed: %v", r)
	}
	if h := a.do("GET", "/api/me/history").json(t)["history"].([]any); len(h) != 1 {
		t.Errorf("A's history = %v", h)
	}
}

func TestUserWritesNeedCSRF(t *testing.T) {
	e := newEnv(t)
	a := e.browser()
	signedIn(t, a.login(e.user(t), ""), "/")
	body := `{"pack":"` + pack + `","path":"Kept"}`
	for name, hdr := range map[string][]string{
		"no token":      {"Origin", publicURL, "Body", body},
		"wrong token":   {"Origin", publicURL, "X-CSRF-Token", "x", "Body", body},
		"sandboxed ZIM": {"Origin", "null", "X-CSRF-Token", a.csrf(), "Body", body},
		"other site":    {"Origin", "https://evil.example", "X-CSRF-Token", a.csrf(), "Body", body},
	} {
		if r := a.do("POST", "/api/me/bookmarks", hdr...); r.Code != http.StatusForbidden {
			t.Errorf("%s = %d", name, r.Code)
		}
	}
	if l := a.do("GET", "/api/me/bookmarks").json(t)["bookmarks"].([]any); len(l) != 0 {
		t.Errorf("a rejected write saved a bookmark: %v", l)
	}
}

func TestHistoryPauseIsEnforced(t *testing.T) {
	e := newEnv(t)
	a := e.browser()
	signedIn(t, a.login(e.user(t), ""), "/")
	if r := a.send("PUT", "/api/me/history/paused", `{"paused":true}`); r.Code != 200 {
		t.Fatalf("pause = %d", r.Code)
	}
	if a.do("GET", "/api/me").json(t)["history_paused"] != true {
		t.Error("GET /api/me doesn't report the pause")
	}
	// A client that ignores its paused state still records nothing.
	if r := a.send("POST", "/api/me/history", `{"pack":"`+pack+`","path":"Kept"}`); r.Code != http.StatusNoContent {
		t.Errorf("record while paused = %d", r.Code)
	}
	h := a.do("GET", "/api/me/history").json(t)
	if len(h["history"].([]any)) != 0 || h["paused"] != true {
		t.Errorf("history while paused = %v", h)
	}
	_ = a.send("PUT", "/api/me/history/paused", `{"paused":false}`)
	_ = a.send("POST", "/api/me/history", `{"pack":"`+pack+`","path":"New_article","title":"New article"}`)
	entry := a.do("GET", "/api/me/history").json(t)["history"].([]any)[0].(map[string]any)
	if entry["pack"] != pack || entry["version"] != "2026-10" || entry["url"] != "/wiki/"+pack+"/New_article" {
		t.Errorf("entry = %v", entry)
	}
}

func TestPreferences(t *testing.T) {
	e := newEnv(t)
	a := e.browser()
	signedIn(t, a.login(e.user(t), ""), "/")
	if p := a.do("GET", "/api/me/preferences").json(t); p["theme"] != "system" || p["font_size"] != 18.0 {
		t.Errorf("defaults = %v", p)
	}
	if r := a.send("PUT", "/api/me/preferences", `{"theme":"dark","font_size":20,"width":"wide","default_pack":"`+pack+`"}`); r.Code != 200 {
		t.Fatalf("save = %d %s", r.Code, r.Body)
	}
	if p := a.do("GET", "/api/me/preferences").json(t); p["theme"] != "dark" || p["width"] != "wide" || p["default_pack"] != pack {
		t.Errorf("saved = %v", p)
	}
	for _, bad := range []string{`{"theme":"neon"}`, `{"font_size":40}`, `{"width":"huge"}`, `{"colour":"red"}`, `[]`} {
		if r := a.send("PUT", "/api/me/preferences", bad); r.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", bad, r.Code)
		}
	}
}

func TestDeleteMyData(t *testing.T) {
	e := newEnv(t)
	a, phone := e.browser(), e.browser()
	signedIn(t, a.login(e.user(t), ""), "/")
	signedIn(t, phone.login(e.user(t), ""), "/")
	_ = a.send("POST", "/api/me/bookmarks", `{"pack":"`+pack+`","path":"Kept"}`)
	_ = a.send("POST", "/api/me/history", `{"pack":"`+pack+`","path":"Kept"}`)
	_ = a.send("PUT", "/api/me/preferences", `{"theme":"dark","font_size":18,"width":"normal"}`)
	if r := a.write("DELETE", "/api/me"); r.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.Code, r.Body)
	}
	for name, b := range map[string]*browser{"this device": a, "other device": phone} {
		if r := b.do("GET", "/api/me"); r.Code != http.StatusUnauthorized {
			t.Errorf("%s after delete = %d", name, r.Code)
		}
	}
	st, err := e.db.UserStats(t.Context())
	if err != nil || st.Users != 0 || st.Bookmarks != 0 || st.History != 0 {
		t.Errorf("left behind: %+v %v", st, err)
	}
	// Signing in again starts afresh.
	signedIn(t, a.login(e.user(t), ""), "/")
	if l := a.do("GET", "/api/me/bookmarks").json(t)["bookmarks"].([]any); len(l) != 0 {
		t.Errorf("bookmarks after re-joining = %v", l)
	}
}

func TestUserRateLimit(t *testing.T) {
	e := newEnv(t)
	a := e.browser()
	signedIn(t, a.login(e.user(t), ""), "/")
	limited := false
	for range 200 {
		if r := a.do("GET", "/api/me/bookmarks"); r.Code == http.StatusTooManyRequests {
			limited = r.Header().Get("Retry-After") != ""
			break
		}
	}
	if !limited {
		t.Error("200 requests in a burst were never limited")
	}
}
