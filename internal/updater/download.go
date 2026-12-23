// SPDX-License-Identifier: MIT

package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// Target is a file to download, as described by its meta4.
type Target struct {
	Name    string // file name, also the .part name in the incoming directory
	Size    int64
	SHA256  []byte
	Mirrors []string
	Meta4   string
}

// ErrChecksum means the finished download didn't match the expected size or SHA-256.
var ErrChecksum = errors.New("download doesn't match the expected size and SHA-256")

var errQuiet = errors.New("quiet hours")

const downloadChunk = 256 << 10

// Downloader fetches one file into <Dir>/<name>.part with Range resume, mirror
// failover, a bandwidth cap, quiet hours, and periodic hash checkpoints so a
// restart doesn't rehash hundreds of gigabytes.
type Downloader struct {
	Client          *http.Client
	Dir             string
	CheckpointEvery int64                             // bytes between checkpoints; default 1 GiB
	Attempts        int                               // consecutive attempts without progress before giving up; default 10
	Backoff         func(attempt int) time.Duration   // default 1 s doubling to 60 s
	StallTimeout    time.Duration                     // no data for this long fails the request; default 60 s
	Limit           func() float64                    // bytes per second, 0 = unlimited; read live
	Quiet           func(time.Time) (bool, time.Time) // pause window; read live
	Progress        func(done, total int64)           // called as bytes arrive
	Log             *slog.Logger
	Now             func() time.Time
	sharedLimiter   func() *rate.Limiter
}

// state is the checkpoint written next to the .part file.
type state struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Meta4  string `json:"meta4"`
	Offset int64  `json:"offset"`
	Hash   []byte `json:"hash"` // sha256 state from encoding.BinaryMarshaler
}

type dl struct {
	*Downloader
	t         Target
	f         *os.File
	h         hash.Hash
	off       int64
	lastCkpt  int64
	statePath string
	limiter   *rate.Limiter
}

func (d *Downloader) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// Fetch downloads t and returns the path of the verified .part file. The
// caller moves it into place.
func (d *Downloader) Fetch(ctx context.Context, t Target) (string, error) {
	if d.CheckpointEvery <= 0 {
		d.CheckpointEvery = 1 << 30
	}
	if d.Attempts <= 0 {
		d.Attempts = 10
	}
	if d.StallTimeout <= 0 {
		d.StallTimeout = 60 * time.Second
	}
	if d.Backoff == nil {
		d.Backoff = func(a int) time.Duration { return min(time.Second<<min(a, 6), time.Minute) }
	}
	part := filepath.Join(d.Dir, t.Name+".part")
	f, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	x := &dl{Downloader: d, t: t, f: f, h: sha256.New(), statePath: part + ".state"}
	if err := x.resume(); err != nil {
		return "", err
	}

	failures, mirror := 0, 0
	for x.off < t.Size {
		if err := x.waitQuiet(ctx); err != nil {
			x.checkpointOnStop()
			return "", err
		}
		before := x.off
		err := x.request(ctx, t.Mirrors[mirror%len(t.Mirrors)])
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			x.checkpointOnStop()
			return "", ctx.Err()
		}
		if errors.Is(err, errQuiet) {
			continue
		}
		if cerr := x.checkpoint(); cerr != nil {
			return "", cerr
		}
		// Only consecutive attempts without progress count toward giving up.
		if x.off > before {
			failures = 0
		} else {
			mirror++ // nothing from this mirror; try the next one
		}
		failures++
		if failures >= d.Attempts {
			return "", fmt.Errorf("download %s: giving up after %d attempts without progress: %w", t.Name, failures, err)
		}
		wait := d.Backoff(failures)
		d.Log.Warn("download interrupted; retrying", "file", t.Name, "offset", x.off, "err", err, "retry_in", wait,
			"mirror", t.Mirrors[mirror%len(t.Mirrors)])
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
	}

	if x.off != t.Size || !bytes.Equal(x.h.Sum(nil), t.SHA256) {
		_ = os.Remove(part)
		_ = os.Remove(x.statePath)
		return "", fmt.Errorf("%s: %w", t.Name, ErrChecksum)
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	_ = os.Remove(x.statePath)
	return part, syncDir(d.Dir)
}

// resume restores progress: from the checkpoint when it's for this exact
// target (dropping any bytes written after it), otherwise by rehashing the
// existing .part from the start.
func (x *dl) resume() error {
	fi, err := x.f.Stat()
	if err != nil {
		return err
	}
	if st, ok := x.readState(); ok && fi.Size() >= st.Offset {
		if err := x.h.(encoding.BinaryUnmarshaler).UnmarshalBinary(st.Hash); err == nil {
			if err := x.f.Truncate(st.Offset); err != nil {
				return err
			}
			x.off, x.lastCkpt = st.Offset, st.Offset
			x.Log.Info("resuming download from checkpoint", "file", x.t.Name, "offset", x.off)
			return nil
		}
		x.h.Reset()
	}
	_ = os.Remove(x.statePath)
	if fi.Size() == 0 {
		return nil
	}
	if fi.Size() > x.t.Size {
		return x.restart()
	}
	x.Log.Info("rehashing partial download", "file", x.t.Name, "bytes", fi.Size())
	if _, err := x.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	n, err := io.Copy(x.h, x.f)
	if err != nil {
		return err
	}
	x.off, x.lastCkpt = n, 0
	return nil
}

func (x *dl) readState() (state, bool) {
	var st state
	b, err := os.ReadFile(x.statePath)
	if err != nil || json.Unmarshal(b, &st) != nil {
		return st, false
	}
	ok := st.Name == x.t.Name && st.Size == x.t.Size && st.SHA256 == hex.EncodeToString(x.t.SHA256) && st.Offset >= 0 && st.Offset <= x.t.Size
	return st, ok
}

func (x *dl) restart() error {
	if err := x.f.Truncate(0); err != nil {
		return err
	}
	_ = os.Remove(x.statePath)
	x.h.Reset()
	x.off, x.lastCkpt = 0, 0
	return nil
}

// checkpointOnStop saves a checkpoint as the download stops. If that fails,
// the next run resumes from the previous checkpoint instead, so it's logged
// rather than returned over the reason for stopping.
func (x *dl) checkpointOnStop() {
	if err := x.checkpoint(); err != nil {
		x.Log.Warn("saving the download checkpoint failed; the next run resumes from the previous one",
			"file", x.t.Name, "offset", x.off, "err", err)
	}
}

// checkpoint makes the data durable before recording how far it got, so the
// saved state is never ahead of what's on disk.
func (x *dl) checkpoint() error {
	if x.off == 0 {
		return nil
	}
	if x.off == x.lastCkpt {
		if _, err := os.Stat(x.statePath); err == nil {
			return nil
		}
	}
	if err := x.f.Sync(); err != nil {
		return err
	}
	hs, err := x.h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return err
	}
	b, err := json.Marshal(state{Name: x.t.Name, Size: x.t.Size, SHA256: hex.EncodeToString(x.t.SHA256), Meta4: x.t.Meta4, Offset: x.off, Hash: hs})
	if err != nil {
		return err
	}
	tmp := x.statePath + ".tmp"
	tf, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := tf.Write(b); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Sync(); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, x.statePath); err != nil {
		return err
	}
	x.lastCkpt = x.off
	return syncDir(filepath.Dir(x.statePath))
}

// waitQuiet waits while Quiet says so (quiet hours, or an admin's pause),
// rechecking at least every minute so a change applies soon.
func (x *dl) waitQuiet(ctx context.Context) error {
	if x.Quiet == nil {
		return nil
	}
	for first := true; ; first = false {
		quiet, until := x.Quiet(x.now())
		if !quiet {
			if !first {
				x.Log.Info("download resumed", "file", x.t.Name)
			}
			return nil
		}
		if first {
			if err := x.checkpoint(); err != nil {
				return err
			}
			x.Log.Info("download paused", "file", x.t.Name, "until", until)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(max(time.Until(until), 10*time.Millisecond), time.Minute)):
		}
	}
}

// request streams from one mirror starting at x.off.
func (x *dl) request(ctx context.Context, mirror string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall := time.AfterFunc(x.StallTimeout, cancel)
	defer stall.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mirror, nil)
	if err != nil {
		return err
	}
	if x.off > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(x.off, 10)+"-")
	}
	resp, err := x.Client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if done, err := x.accept(resp, mirror); done || err != nil {
		return err
	}
	if _, err := x.f.Seek(x.off, io.SeekStart); err != nil {
		return err
	}
	return x.copyFrom(ctx, resp.Body, mirror, func() { stall.Reset(x.StallTimeout) })
}

// accept checks a mirror's answer before its body is read: a 206 must start
// at x.off and a 200 must be the whole file (starting over if it ignored the
// Range). done means the file is already complete.
func (x *dl) accept(resp *http.Response, mirror string) (done bool, err error) {
	switch {
	case resp.StatusCode == http.StatusPartialContent && x.off > 0:
		start, total, err := parseContentRange(resp.Header.Get("Content-Range"))
		if err != nil || start != x.off || (total >= 0 && total != x.t.Size) {
			return false, fmt.Errorf("%s: unexpected Content-Range %q", mirror, resp.Header.Get("Content-Range"))
		}
	case resp.StatusCode == http.StatusOK:
		if x.off > 0 {
			// The server ignored Range; start over rather than append a second copy.
			x.Log.Warn("mirror ignored Range; restarting from the beginning", "file", x.t.Name, "mirror", mirror)
			if err := x.restart(); err != nil {
				return false, err
			}
		}
		if resp.ContentLength >= 0 && resp.ContentLength != x.t.Size {
			return false, fmt.Errorf("%s: size %d, want %d", mirror, resp.ContentLength, x.t.Size)
		}
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && x.off == x.t.Size:
		return true, nil
	default:
		return false, fmt.Errorf("%s: %s", mirror, resp.Status)
	}
	return false, nil
}

// copyFrom appends body to the .part file and the running hash until the
// file is complete, throttled to the bandwidth cap, checkpointing as it goes
// and stopping for quiet hours. progressed is called whenever bytes arrive.
func (x *dl) copyFrom(ctx context.Context, body io.Reader, mirror string, progressed func()) error {
	buf := make([]byte, downloadChunk)
	for x.off < x.t.Size {
		if x.Quiet != nil {
			if quiet, _ := x.Quiet(x.now()); quiet {
				return errQuiet
			}
		}
		n, rerr := body.Read(buf)
		if n > 0 {
			progressed()
			if err := x.write(ctx, buf[:n], mirror); err != nil {
				return err
			}
		}
		if rerr == io.EOF {
			if x.off < x.t.Size {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}

// write appends one chunk, after waiting for the bandwidth cap.
func (x *dl) write(ctx context.Context, b []byte, mirror string) error {
	if x.off+int64(len(b)) > x.t.Size {
		return fmt.Errorf("%s: more data than the expected %d bytes", mirror, x.t.Size)
	}
	if err := x.throttle(ctx, len(b)); err != nil {
		return err
	}
	w, werr := x.f.Write(b)
	x.h.Write(b[:w])
	x.off += int64(w)
	if werr != nil {
		return werr
	}
	if x.Progress != nil {
		x.Progress(x.off, x.t.Size)
	}
	if x.off-x.lastCkpt >= x.CheckpointEvery {
		return x.checkpoint()
	}
	return nil
}

func (x *dl) throttle(ctx context.Context, n int) error {
	if x.sharedLimiter != nil {
		if limiter := x.sharedLimiter(); limiter != nil {
			return limiter.WaitN(ctx, n)
		}
		return nil
	}
	if x.Limit == nil {
		return nil
	}
	bps := x.Limit()
	if bps <= 0 {
		x.limiter = nil
		return nil
	}
	if x.limiter == nil || x.limiter.Limit() != rate.Limit(bps) {
		x.limiter = rate.NewLimiter(rate.Limit(bps), downloadChunk)
	}
	return x.limiter.WaitN(ctx, n)
}

// parseContentRange reads "bytes start-end/total"; total is -1 when "*".
func parseContentRange(s string) (start, total int64, err error) {
	rest, ok := strings.CutPrefix(s, "bytes ")
	rng, tot, ok2 := strings.Cut(rest, "/")
	a, _, ok3 := strings.Cut(rng, "-")
	if !ok || !ok2 || !ok3 {
		return 0, 0, fmt.Errorf("bad Content-Range %q", s)
	}
	if start, err = strconv.ParseInt(a, 10, 64); err != nil {
		return 0, 0, err
	}
	if tot == "*" {
		return start, -1, nil
	}
	total, err = strconv.ParseInt(tot, 10, 64)
	return start, total, err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
