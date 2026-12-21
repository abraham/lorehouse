// SPDX-License-Identifier: MIT

// Package notify sends updater events to ntfy and a JSON webhook, and pings
// healthchecks.io after each run. Delivery is best effort: failures are logged.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/abraham/lorehouse/internal/settings"
)

type Kind string

const (
	NewVersion Kind = "new_version"
	Failure    Kind = "failure"
	LowDisk    Kind = "low_disk"
	Test       Kind = "test"
)

type Event struct {
	Kind    Kind   `json:"event"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

type Notifier struct {
	Client *http.Client
	Config func() settings.Notify
	Log    *slog.Logger
}

func New(cfg func() settings.Notify, log *slog.Logger) *Notifier {
	return &Notifier{Client: &http.Client{Timeout: 15 * time.Second}, Config: cfg, Log: log}
}

var ntfyTags = map[Kind]string{NewVersion: "collections", Failure: "warning", LowDisk: "floppy_disk", Test: "wave"}

// Send delivers ev to every configured channel. A nil Notifier does nothing.
func (n *Notifier) Send(ctx context.Context, ev Event) {
	if n == nil {
		return
	}
	c := n.Config()
	if c.Ntfy != "" {
		h := http.Header{"Title": {ev.Title}, "Tags": {ntfyTags[ev.Kind]}}
		if ev.Kind != NewVersion {
			h.Set("Priority", "high")
		}
		n.post(ctx, "ntfy", c.Ntfy, h, []byte(ev.Message))
	}
	if c.Webhook != "" {
		body, _ := json.Marshal(struct {
			Event
			Time time.Time `json:"time"`
		}{ev, time.Now().UTC()})
		n.post(ctx, "webhook", c.Webhook, http.Header{"Content-Type": {"application/json"}}, body)
	}
}

// Heartbeat pings healthchecks.io: the URL on success, URL/fail otherwise.
func (n *Notifier) Heartbeat(ctx context.Context, ok bool, summary string) {
	if n == nil {
		return
	}
	u := n.Config().Healthchecks
	if u == "" {
		return
	}
	if !ok {
		u = strings.TrimSuffix(u, "/") + "/fail"
	}
	n.post(ctx, "healthchecks", u, http.Header{"Content-Type": {"text/plain"}}, []byte(summary))
}

func (n *Notifier) post(ctx context.Context, channel, url string, h http.Header, body []byte) {
	if err := n.do(ctx, url, h, body); err != nil {
		n.Log.Warn("notification not sent", "channel", channel, "err", err)
	}
}

func (n *Notifier) do(ctx context.Context, url string, h http.Header, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return withoutURL(err)
	}
	for k, v := range h {
		req.Header[k] = v
	}
	resp, err := n.Client.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("status %s", resp.Status)
	}
	return nil
}

// withoutURL drops the URL from a *url.Error: it can hold a token (ntfy
// topic, webhook secret, Healthchecks UUID), and errors go to logs and Test.
func withoutURL(err error) error {
	if ue, ok := errors.AsType[*neturl.Error](err); ok {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}

// Test sends a test message to every configured channel, ntfy and webhook
// as an event and Healthchecks.io as a success ping, and reports each
// channel's result. Settings use it for their "send a test" button.
func (n *Notifier) Test(ctx context.Context) map[string]string {
	out := map[string]string{}
	if n == nil {
		return out
	}
	c := n.Config()
	result := func(err error) string {
		if err != nil {
			return err.Error()
		}
		return "ok"
	}
	ev := Event{Kind: Test, Title: "Lorehouse test", Message: "Notifications from Lorehouse reach you."}
	if c.Ntfy != "" {
		out["ntfy"] = result(n.do(ctx, c.Ntfy, http.Header{"Title": {ev.Title}, "Tags": {ntfyTags[Test]}}, []byte(ev.Message)))
	}
	if c.Webhook != "" {
		body, _ := json.Marshal(struct {
			Event
			Time time.Time `json:"time"`
		}{ev, time.Now().UTC()})
		out["webhook"] = result(n.do(ctx, c.Webhook, http.Header{"Content-Type": {"application/json"}}, body))
	}
	if c.Healthchecks != "" {
		out["healthchecks"] = result(n.do(ctx, c.Healthchecks, http.Header{"Content-Type": {"text/plain"}}, []byte("test")))
	}
	return out
}
