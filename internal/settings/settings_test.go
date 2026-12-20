// SPDX-License-Identifier: MIT

package settings

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abraham/lorehouse/internal/store"
)

func TestParseYAML(t *testing.T) {
	s, err := ParseYAML([]byte(`
packs:
  - { name: wikipedia_en_all, flavour: maxi }
keep: 3
quiet_hours: "08:00-23:00"
notify: { ntfy: https://ntfy.sh/topic }
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Packs) != 1 || s.Packs[0].Flavour != "maxi" || s.Keep != 3 || s.Schedule != "0 4 * * *" || s.Notify.Ntfy == "" {
		t.Errorf("settings = %+v", s)
	}
	if s, err := ParseYAML(nil); err != nil || s.Keep != 2 || s.Packs == nil {
		t.Errorf("empty file = %+v, %v", s, err)
	}
	for in, want := range map[string]string{
		"kep: 3":                                    "field kep not found",
		"keep: 0":                                   "keep: must be 1 to 100",
		"schedule: every day":                       "schedule:",
		"quiet_hours: 8-23":                         "quiet_hours:",
		"catalog: ftp://x":                          "catalog:",
		"packs: [{name: a}, {name: a}]":             "listed twice",
		"packs: [{name: ../a}]":                     "invalid name",
		"notify: {webhook: 'not a url'}":            "notify.webhook",
		"min_free_gb: -1\nbandwidth_limit_mbps: -1": "min_free_gb",
	} {
		if _, err := ParseYAML([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want %q", in, err, want)
		}
	}
}

func TestQuietHours(t *testing.T) {
	day := func(h, m int) time.Time { return time.Date(2026, 12, 19, h, m, 0, 0, time.UTC) }
	q, _ := ParseQuietHours("08:00-23:00")
	if on, until := q.Active(day(12, 0)); !on || !until.Equal(day(23, 0)) {
		t.Errorf("noon: %v %v", on, until)
	}
	if on, _ := q.Active(day(23, 0)); on {
		t.Error("end is exclusive")
	}
	night, _ := ParseQuietHours("22:00-06:30")
	if on, until := night.Active(day(23, 15)); !on || !until.Equal(day(6, 30).AddDate(0, 0, 1)) {
		t.Errorf("late: %v %v", on, until)
	}
	if on, until := night.Active(day(5, 0)); !on || !until.Equal(day(6, 30)) {
		t.Errorf("early: %v %v", on, until)
	}
	if on, _ := night.Active(day(12, 0)); on {
		t.Error("midday is outside a night window")
	}
	if on, _ := (QuietHours{}).Active(day(12, 0)); on {
		t.Error("no window configured")
	}
}

func TestStoreSeedsOnceAndUpdates(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	seed := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(seed, []byte("keep: 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Load(t.Context(), db, seed, log)
	if err != nil || st.Get().Keep != 5 {
		t.Fatalf("seeded keep = %d, %v", st.Get().Keep, err)
	}
	// The seed only applies on first boot.
	_ = os.WriteFile(seed, []byte("keep: 9\n"), 0o644)
	st, _ = Load(t.Context(), db, seed, log)
	if st.Get().Keep != 5 {
		t.Errorf("config.yaml re-applied after first boot: keep = %d", st.Get().Keep)
	}

	var got Settings
	st.OnChange(func(s Settings) { got = s })
	bad := st.Get()
	bad.Keep = 0
	if err := st.Update(t.Context(), bad); err == nil || st.Get().Keep != 5 {
		t.Error("invalid update accepted")
	}
	ok := st.Get()
	ok.Schedule = "30 2 * * *"
	if err := st.Update(t.Context(), ok); err != nil || got.Schedule != "30 2 * * *" {
		t.Fatalf("update: %v, listener saw %q", err, got.Schedule)
	}
	st, _ = Load(t.Context(), db, seed, log)
	if st.Get().Schedule != "30 2 * * *" {
		t.Error("update not persisted")
	}
}

// Callers get and hand over copies: changing one never touches the stored settings.
func TestStoreCopiesSettings(t *testing.T) {
	st := newStore(t)
	s := st.Get()
	s.Packs = append(s.Packs[:0], Pack{Name: "a", Flavour: "maxi"})
	if err := st.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	got := st.Get()
	got.Packs[0].Name = "changed by a reader"
	s.Packs[0].Name = "changed by the writer"
	if p := st.Get().Packs; len(p) != 1 || p[0].Name != "a" {
		t.Errorf("stored packs = %v", p)
	}
}

func newStore(t *testing.T) *Runtime {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := Load(t.Context(), db, filepath.Join(t.TempDir(), "none.yaml"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return st
}
