// SPDX-License-Identifier: MIT

// Package settings holds Lorehouse's runtime settings: which packs to keep up
// to date, retention, schedule and limits. They live in SQLite, are seeded
// from config.yaml on first boot, and are edited in Settings later.
package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
	"go.yaml.in/yaml/v3"

	"github.com/abraham/lorehouse/internal/opds"
	"github.com/abraham/lorehouse/internal/store"
)

type Pack struct {
	Name    string `yaml:"name" json:"name"`       // ZIM Name, e.g. wikipedia_en_all
	Flavour string `yaml:"flavour" json:"flavour"` // e.g. maxi, nopic, mini
}

func (p Pack) String() string {
	if p.Flavour == "" {
		return p.Name
	}
	return p.Name + " (" + p.Flavour + ")"
}

type Notify struct {
	Ntfy         string `yaml:"ntfy" json:"ntfy"`                 // https://ntfy.sh/<topic>
	Webhook      string `yaml:"webhook" json:"webhook"`           // receives a JSON POST per event
	Healthchecks string `yaml:"healthchecks" json:"healthchecks"` // pinged after each run; /fail on failure
}

type MCP struct {
	Enabled          bool `yaml:"enabled" json:"enabled"`
	RatePerMin       int  `yaml:"rate_per_min" json:"rate_per_min"`
	ConcurrencyPerIP int  `yaml:"concurrency_per_ip" json:"concurrency_per_ip"`
}

type Users struct {
	HistoryRetentionDays int `yaml:"history_retention_days" json:"history_retention_days"`
	InactiveUserDays     int `yaml:"inactive_user_days" json:"inactive_user_days"`
}

type Settings struct {
	Packs              []Pack  `yaml:"packs" json:"packs"`
	Keep               int     `yaml:"keep" json:"keep"`         // versions kept per pack
	Schedule           string  `yaml:"schedule" json:"schedule"` // cron, server-local time
	Catalog            string  `yaml:"catalog" json:"catalog"`   // OPDS entries endpoint
	MinFreeGB          float64 `yaml:"min_free_gb" json:"min_free_gb"`
	BandwidthLimitMbps float64 `yaml:"bandwidth_limit_mbps" json:"bandwidth_limit_mbps"` // 0 = unlimited
	QuietHours         string  `yaml:"quiet_hours" json:"quiet_hours"`                   // "HH:MM-HH:MM": downloads pause
	Notify             Notify  `yaml:"notify" json:"notify"`
	MCP                MCP     `yaml:"mcp" json:"mcp"`
	Users              Users   `yaml:"users" json:"users"`
}

func Defaults() Settings {
	return Settings{
		Packs:     []Pack{},
		Keep:      2,
		Schedule:  "0 4 * * *",
		Catalog:   "https://library.kiwix.org/catalog/v2/entries",
		MinFreeGB: 50,
		MCP:       MCP{Enabled: true, RatePerMin: 60, ConcurrencyPerIP: 4},
		Users:     Users{HistoryRetentionDays: 90, InactiveUserDays: 365},
	}
}

// ParseYAML reads config.yaml over the defaults. Unknown keys are errors, so
// typos don't silently fall back to defaults.
func ParseYAML(b []byte) (Settings, error) {
	s := Defaults()
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil && !errors.Is(err, io.EOF) { // an empty file means defaults
		return s, fmt.Errorf("config.yaml: %w", err)
	}
	if s.Packs == nil {
		s.Packs = []Pack{}
	}
	return s, s.Validate()
}

func (s Settings) Validate() error {
	var errs []error
	if s.Keep < 1 || s.Keep > 100 {
		errs = append(errs, fmt.Errorf("keep: must be 1 to 100, got %d", s.Keep))
	}
	if _, err := cron.ParseStandard(s.Schedule); err != nil {
		errs = append(errs, fmt.Errorf("schedule: %w", err))
	}
	if u, err := url.Parse(s.Catalog); err != nil || !opds.Secure(u) {
		errs = append(errs, fmt.Errorf("catalog: must be an https URL (http only for localhost), got %q", s.Catalog))
	}
	if s.MinFreeGB < 0 {
		errs = append(errs, errors.New("min_free_gb: must not be negative"))
	}
	if s.BandwidthLimitMbps < 0 {
		errs = append(errs, errors.New("bandwidth_limit_mbps: must not be negative"))
	}
	if _, err := ParseQuietHours(s.QuietHours); err != nil {
		errs = append(errs, err)
	}
	if s.MCP.RatePerMin < 1 || s.MCP.RatePerMin > 100_000 {
		errs = append(errs, fmt.Errorf("mcp.rate_per_min: must be 1 to 100000, got %d", s.MCP.RatePerMin))
	}
	if s.MCP.ConcurrencyPerIP < 1 || s.MCP.ConcurrencyPerIP > 1000 {
		errs = append(errs, fmt.Errorf("mcp.concurrency_per_ip: must be 1 to 1000, got %d", s.MCP.ConcurrencyPerIP))
	}
	if s.Users.HistoryRetentionDays < 0 || s.Users.InactiveUserDays < 0 {
		errs = append(errs, errors.New("users: retention days must not be negative (0 keeps forever)"))
	}
	seen := map[Pack]bool{}
	for i, p := range s.Packs {
		if p.Name == "" || strings.ContainsAny(p.Name, "/\\ ") {
			errs = append(errs, fmt.Errorf("packs[%d]: invalid name %q", i, p.Name))
		}
		if seen[p] {
			errs = append(errs, fmt.Errorf("packs[%d]: %s is listed twice", i, p))
		}
		seen[p] = true
	}
	for name, v := range map[string]string{"notify.ntfy": s.Notify.Ntfy, "notify.webhook": s.Notify.Webhook, "notify.healthchecks": s.Notify.Healthchecks} {
		if v == "" {
			continue
		}
		if u, err := url.Parse(v); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			errs = append(errs, fmt.Errorf("%s: must be an http(s) URL", name))
		}
	}
	return errors.Join(errs...)
}

// QuietHours is a daily window, in server-local time, when downloads pause.
type QuietHours struct {
	set        bool
	start, end time.Duration // offsets from midnight
}

// ParseQuietHours accepts "" (none) or "HH:MM-HH:MM"; the window may wrap midnight.
func ParseQuietHours(s string) (QuietHours, error) {
	if s == "" {
		return QuietHours{}, nil
	}
	a, b, ok := strings.Cut(s, "-")
	start, err1 := time.Parse("15:04", strings.TrimSpace(a))
	end, err2 := time.Parse("15:04", strings.TrimSpace(b))
	if !ok || err1 != nil || err2 != nil || start.Equal(end) {
		return QuietHours{}, fmt.Errorf("quiet_hours: must look like 08:00-23:00, got %q", s)
	}
	off := func(t time.Time) time.Duration {
		return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute
	}
	return QuietHours{set: true, start: off(start), end: off(end)}, nil
}

// Active reports whether now falls inside the window and, if so, when it ends.
func (q QuietHours) Active(now time.Time) (bool, time.Time) {
	if !q.set {
		return false, time.Time{}
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	t := now.Sub(midnight)
	switch {
	case q.start < q.end && t >= q.start && t < q.end:
		return true, midnight.Add(q.end)
	case q.start > q.end && t >= q.start:
		return true, midnight.AddDate(0, 0, 1).Add(q.end)
	case q.start > q.end && t < q.end:
		return true, midnight.Add(q.end)
	}
	return false, time.Time{}
}

// Storage persists the settings document. *store.Store implements it; it
// answers store.ErrNotFound before the first save.
type Storage interface {
	Settings(ctx context.Context) ([]byte, error)
	SaveSettings(ctx context.Context, value []byte, now time.Time) error
}

// Runtime keeps the current settings in memory, backed by SQLite.
type Runtime struct {
	db  Storage
	log *slog.Logger

	mu        sync.RWMutex
	cur       Settings
	listeners []func(Settings)
}

// Load returns the stored settings. On first boot it seeds them from
// seedPath (config.yaml) if that file exists, otherwise from the defaults.
func Load(ctx context.Context, db Storage, seedPath string, log *slog.Logger) (*Runtime, error) {
	st := &Runtime{db: db, log: log}
	b, err := db.Settings(ctx)
	switch {
	case err == nil:
		s := Defaults()
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("settings: stored value: %w", err)
		}
		st.cur = s
		if _, err := os.Stat(seedPath); err == nil {
			log.Info("config file ignored: settings are already stored; change them in Settings", "path", seedPath)
		}
		return st, nil
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	s := Defaults()
	if raw, err := os.ReadFile(seedPath); err == nil {
		if s, err = ParseYAML(raw); err != nil {
			return nil, err
		}
		log.Info("settings seeded from config file", "path", seedPath, "packs", len(s.Packs))
	} else if errors.Is(err, os.ErrNotExist) {
		log.Info("no config file; settings start from defaults", "path", seedPath)
	} else {
		return nil, err
	}
	if err := st.save(ctx, s); err != nil {
		return nil, err
	}
	st.cur = s
	return st, nil
}

// Get returns a copy of the current settings, so callers can change it
// (or decode JSON into it) without touching the live settings.
func (st *Runtime) Get() Settings {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.cur.clone()
}

// clone copies s deeply; Packs is its only reference field.
func (s Settings) clone() Settings {
	s.Packs = slices.Clone(s.Packs)
	return s
}

// Update validates, saves and applies new settings, then notifies listeners.
// It keeps its own copy, so the caller's later changes don't leak in.
func (st *Runtime) Update(ctx context.Context, s Settings) error {
	s = s.clone()
	if err := s.Validate(); err != nil {
		return err
	}
	if err := st.save(ctx, s); err != nil {
		return err
	}
	st.mu.Lock()
	st.cur = s
	ls := append([]func(Settings){}, st.listeners...)
	st.mu.Unlock()
	for _, f := range ls {
		f(s.clone())
	}
	return nil
}

// OnChange registers f to run after every successful Update.
func (st *Runtime) OnChange(f func(Settings)) {
	st.mu.Lock()
	st.listeners = append(st.listeners, f)
	st.mu.Unlock()
}

func (st *Runtime) save(ctx context.Context, s Settings) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return st.db.SaveSettings(ctx, b, time.Now())
}
