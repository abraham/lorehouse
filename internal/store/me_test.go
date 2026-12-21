// SPDX-License-Identifier: MIT

package store

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func twoUsers(t *testing.T) (*Store, User, User) {
	t.Helper()
	s := open(t)
	now := time.Unix(1_800_000_000, 0)
	a, err := s.UpsertUser(t.Context(), "https://idp", "a", "a@x", "A", now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.UpsertUser(t.Context(), "https://idp", "b", "b@x", "B", now)
	if err != nil {
		t.Fatal(err)
	}
	return s, a, b
}

func TestBookmarks(t *testing.T) {
	t.Parallel()
	s, a, b := twoUsers(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	bm := Bookmark{Collection: "wiki", Path: "Bowline", Title: "Bowline", VersionDate: "2026-10", List: "reading"}
	got, err := s.AddBookmark(ctx, a.ID, bm, now)
	if err != nil || got.ID == 0 || !got.ReadAt.IsZero() {
		t.Fatalf("add = %+v, %v", got, err)
	}
	if again, err := s.AddBookmark(ctx, a.ID, bm, now); !errors.Is(err, ErrExists) || again.ID != got.ID {
		t.Errorf("duplicate = %+v, %v", again, err)
	}
	bm.List = "bookmarks" // the same article on the other list is separate
	if _, err := s.AddBookmark(ctx, a.ID, bm, now); err != nil {
		t.Fatal(err)
	}

	yes, no := true, false
	read := now.Add(time.Hour)
	if u, err := s.UpdateBookmark(ctx, a.ID, got.ID, BookmarkUpdate{Read: &yes}, read); err != nil || !u.ReadAt.Equal(read) {
		t.Errorf("mark read = %+v, %v", u, err)
	}
	if u, _ := s.UpdateBookmark(ctx, a.ID, got.ID, BookmarkUpdate{Read: &yes}, read.Add(time.Hour)); !u.ReadAt.Equal(read) {
		t.Error("marking read again moved read_at")
	}
	if l, _, _ := s.Bookmarks(ctx, a.ID, BookmarkQuery{List: "reading", Read: &yes}); len(l) != 1 {
		t.Errorf("read filter = %d", len(l))
	}
	if l, _, _ := s.Bookmarks(ctx, a.ID, BookmarkQuery{List: "reading", Read: &no}); len(l) != 0 {
		t.Errorf("unread filter = %d", len(l))
	}
	if u, _ := s.UpdateBookmark(ctx, a.ID, got.ID, BookmarkUpdate{Read: &no}, now); !u.ReadAt.IsZero() {
		t.Error("mark unread kept read_at")
	}

	// B can't see, change or delete A's bookmark.
	if l, _, _ := s.Bookmarks(ctx, b.ID, BookmarkQuery{}); len(l) != 0 {
		t.Errorf("B sees %d bookmarks", len(l))
	}
	note := "mine"
	if _, err := s.UpdateBookmark(ctx, b.ID, got.ID, BookmarkUpdate{Note: &note}, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("B update = %v", err)
	}
	if err := s.DeleteBookmark(ctx, b.ID, got.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B delete = %v", err)
	}
	if err := s.DeleteBookmark(ctx, a.ID, got.ID); err != nil {
		t.Errorf("A delete = %v", err)
	}

	s.limits.Bookmarks = 2
	if _, err := s.AddBookmark(ctx, a.ID, Bookmark{Collection: "wiki", Path: "X", Title: "X", List: "bookmarks"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddBookmark(ctx, a.ID, Bookmark{Collection: "wiki", Path: "Y", Title: "Y", List: "bookmarks"}, now); !errors.Is(err, ErrFull) {
		t.Errorf("over the cap = %v", err)
	}
}

func TestHistory(t *testing.T) {
	t.Parallel()
	s, a, b := twoUsers(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	view := func(u User, path string, at time.Time) {
		t.Helper()
		if err := s.AddHistory(ctx, u.ID, HistoryEntry{Collection: "wiki", Path: path, Title: path, VersionDate: "2026-10"}, at); err != nil {
			t.Fatal(err)
		}
	}
	view(a, "One", now)
	view(a, "One", now.Add(time.Minute)) // consecutive repeat: moves the entry
	view(a, "Two", now.Add(2*time.Minute))
	view(a, "One", now.Add(3*time.Minute)) // not consecutive: a new entry
	view(b, "Other", now)
	h, err := s.History(ctx, a.ID, HistoryCursor{}, 10)
	if err != nil || len(h) != 3 || h[0].Path != "One" || h[1].Path != "Two" || !h[2].ViewedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("history = %+v, %v", h, err)
	}
	if older, _ := s.History(ctx, a.ID, HistoryCursor{h[0].ViewedAt, h[0].ID}, 10); len(older) != 2 {
		t.Errorf("before = %d entries", len(older))
	}
	if err := s.DeleteHistoryEntry(ctx, b.ID, h[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B deleting A's entry = %v", err)
	}
	if n, _ := s.DeleteHistory(ctx, a.ID, now.Add(90*time.Second), now.Add(150*time.Second)); n != 1 {
		t.Errorf("range delete = %d", n)
	}
	if n, _ := s.DeleteHistory(ctx, a.ID, time.Time{}, time.Time{}); n != 2 {
		t.Errorf("clear = %d", n)
	}
	if h, _ := s.History(ctx, b.ID, HistoryCursor{}, 10); len(h) != 1 {
		t.Error("clearing A's history touched B's")
	}

	s.limits.History = 3
	for i, p := range []string{"p1", "p2", "p3", "p4", "p5"} {
		view(a, p, now.Add(time.Duration(i)*time.Second))
	}
	if h, _ := s.History(ctx, a.ID, HistoryCursor{}, 10); len(h) != 3 || h[2].Path != "p3" {
		t.Errorf("capped history = %+v", h)
	}

	if n, _ := s.PurgeHistory(ctx, now.Add(3*time.Second)); n != 2 { // p3 for A, Other for B
		t.Errorf("purge = %d", n)
	}
}

// Pages of history don't lose views that share a second across a page boundary.
func TestHistoryPagingWithinASecond(t *testing.T) {
	s, a, _ := twoUsers(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	for i := range 7 {
		p := fmt.Sprint(i)
		if err := s.AddHistory(ctx, a.ID, HistoryEntry{Collection: "w", Path: p, Title: p}, now); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	cur := HistoryCursor{}
	for {
		page, err := s.History(ctx, a.ID, cur, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, e := range page {
			seen = append(seen, e.Path)
		}
		last := page[len(page)-1]
		cur = HistoryCursor{last.ViewedAt, last.ID}
	}
	if fmt.Sprint(seen) != "[6 5 4 3 2 1 0]" {
		t.Errorf("paged = %v", seen)
	}
}

func TestBookmarkPagesSearchAndSort(t *testing.T) {
	s, a, _ := twoUsers(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	for i, title := range []string{"Bowline", "sheet bend", "Clove hitch", "100%_knot"} {
		b := Bookmark{Collection: "w", Path: fmt.Sprint(i), Title: title, List: "bookmarks", Note: map[bool]string{true: "loop"}[i == 2]}
		if _, err := s.AddBookmark(ctx, a.ID, b, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	titles := func(q BookmarkQuery) (string, int) {
		t.Helper()
		bs, total, err := s.Bookmarks(ctx, a.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, b := range bs {
			out = append(out, b.Title)
		}
		return strings.Join(out, ","), total
	}
	for _, tc := range []struct {
		q     BookmarkQuery
		want  string
		total int
	}{
		{BookmarkQuery{Limit: 2}, "100%_knot,Clove hitch", 4},
		{BookmarkQuery{Limit: 2, Offset: 2}, "sheet bend,Bowline", 4},
		{BookmarkQuery{Sort: "oldest", Limit: 1}, "Bowline", 4},
		{BookmarkQuery{Sort: "title"}, "100%_knot,Bowline,Clove hitch,sheet bend", 4},
		{BookmarkQuery{Search: "BEND"}, "sheet bend", 1},
		{BookmarkQuery{Search: "loop"}, "Clove hitch", 1}, // in the note
		{BookmarkQuery{Search: "%_"}, "100%_knot", 1},     // LIKE wildcards are literal
	} {
		if got, total := titles(tc.q); got != tc.want || total != tc.total {
			t.Errorf("%+v = %q (%d), want %q (%d)", tc.q, got, total, tc.want, tc.total)
		}
	}
}

func TestDeleteUserRemovesEverything(t *testing.T) {
	s, a, b := twoUsers(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	_, _ = s.AddBookmark(ctx, a.ID, Bookmark{Collection: "w", Path: "p", Title: "p", List: "bookmarks"}, now)
	_ = s.AddHistory(ctx, a.ID, HistoryEntry{Collection: "w", Path: "p", Title: "p"}, now)
	_ = s.SavePreferences(ctx, a.ID, []byte(`{"theme":"dark"}`))
	_ = s.SetHistoryPaused(ctx, a.ID, true)
	_ = s.CreateSession(ctx, Session{ID: "s1", UserID: a.ID, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour), AuthenticatedAt: now, CSRFToken: "x"})
	_, _ = s.AddBookmark(ctx, b.ID, Bookmark{Collection: "w", Path: "p", Title: "p", List: "bookmarks"}, now)

	if p, _ := s.HistoryPaused(ctx, a.ID); !p {
		t.Error("pause not stored")
	}
	if err := s.DeleteUser(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	var rows int
	for _, q := range []string{`SELECT count(*) FROM bookmarks WHERE user_id = ?`, `SELECT count(*) FROM history WHERE user_id = ?`,
		`SELECT count(*) FROM preferences WHERE user_id = ?`, `SELECT count(*) FROM sessions WHERE user_id = ?`, `SELECT count(*) FROM users WHERE id = ?`} {
		if err := s.db.QueryRowContext(ctx, q, a.ID).Scan(&rows); err != nil || rows != 0 {
			t.Errorf("%s = %d, %v", q, rows, err)
		}
	}
	if st, _ := s.UserStats(ctx); st.Users != 1 || st.Bookmarks != 1 || st.History != 0 {
		t.Errorf("stats = %+v", st)
	}
	if n, _ := s.PurgeInactiveUsers(ctx, now.Add(time.Second)); n != 1 {
		t.Errorf("inactive purge = %d", n)
	}
}

// Read-then-write transactions from several connections at once must wait
// for each other rather than fail with "database is locked".
func TestConcurrentWrites(t *testing.T) {
	s := open(t)
	ctx, now := t.Context(), time.Unix(1_800_000_000, 0)
	const writers, each = 8, 50
	users := make([]User, writers)
	for i := range users {
		u, err := s.UpsertUser(ctx, "https://idp", fmt.Sprint(i), "", "", now)
		if err != nil {
			t.Fatal(err)
		}
		users[i] = u
	}
	errs := make(chan error, writers*each*2)
	var wg sync.WaitGroup
	for _, u := range users {
		wg.Go(func() {
			for j := range each {
				p := fmt.Sprint(j)
				errs <- s.AddHistory(ctx, u.ID, HistoryEntry{Collection: "w", Path: p, Title: p}, now)
				_, err := s.AddBookmark(ctx, u.ID, Bookmark{Collection: "w", Path: p, Title: p, List: "bookmarks"}, now)
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	failed := 0
	var first error
	for err := range errs {
		if err != nil {
			failed++
			first = cmp.Or(first, err)
		}
	}
	if failed > 0 {
		t.Fatalf("%d of %d writes failed, first: %v", failed, writers*each*2, first)
	}
	if st, _ := s.UserStats(ctx); st.History != writers*each || st.Bookmarks != writers*each {
		t.Errorf("stats = %+v", st)
	}
}
