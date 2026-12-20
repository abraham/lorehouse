// SPDX-License-Identifier: MIT

package updater

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// mirror serves data with optional faults.
type mirror struct {
	data        []byte
	status      int   // if set, every request gets this status
	ignoreRange bool  // answer 200 with the whole file even for Range requests
	failAfter   int64 // drop the connection after this many body bytes, once; 0 = never

	mu     sync.Mutex
	ranges []string
	failed bool
}

func (m *mirror) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.ranges = append(m.ranges, r.Header.Get("Range"))
	fail := m.failAfter > 0 && !m.failed
	m.failed = m.failed || fail
	m.mu.Unlock()
	if m.status != 0 {
		w.WriteHeader(m.status)
		return
	}
	start := int64(0)
	if rg := r.Header.Get("Range"); rg != "" && !m.ignoreRange {
		start, _ = strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"), 10, 64)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(m.data)-1, len(m.data)))
		w.Header().Set("Content-Length", strconv.Itoa(len(m.data)-int(start)))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(m.data)))
	}
	body := m.data[start:]
	if fail {
		_, _ = w.Write(body[:m.failAfter])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write(body)
}

func (m *mirror) rangesSeen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.ranges...)
}

func testData(t *testing.T, n int) ([]byte, []byte) {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return b, sum[:]
}

func newDownloader(t *testing.T) *Downloader {
	t.Helper()
	return &Downloader{
		Client:          http.DefaultClient,
		Dir:             t.TempDir(),
		CheckpointEvery: 64 << 10,
		Attempts:        4,
		Backoff:         func(int) time.Duration { return time.Millisecond },
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func serve(t *testing.T, m *mirror) string {
	t.Helper()
	s := httptest.NewServer(m)
	t.Cleanup(s.Close)
	return s.URL + "/f.zim"
}

func checkFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("downloaded file differs (%d bytes, want %d)", len(got), len(want))
	}
	if _, err := os.Stat(path + ".state"); !errors.Is(err, os.ErrNotExist) {
		t.Error("checkpoint left behind after a verified download")
	}
}

// writeCheckpoint writes a .part holding partData and a state at offset off over data[:off].
func writeCheckpoint(t *testing.T, d *Downloader, tg Target, data, partData []byte, off int64, name string) {
	t.Helper()
	h := sha256.New()
	h.Write(data[:off])
	hs, _ := h.(encoding.BinaryMarshaler).MarshalBinary()
	st, _ := json.Marshal(state{Name: name, Size: tg.Size, SHA256: hex.EncodeToString(tg.SHA256), Offset: off, Hash: hs})
	part := filepath.Join(d.Dir, tg.Name+".part")
	if err := os.WriteFile(part, partData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part+".state", st, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFetchFresh(t *testing.T) {
	data, sum := testData(t, 1<<20)
	m := &mirror{data: data}
	d := newDownloader(t)
	var last int64
	d.Progress = func(done, total int64) { last = done }
	path, err := d.Fetch(t.Context(), Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, m)}})
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if last != int64(len(data)) {
		t.Errorf("progress ended at %d", last)
	}
}

func TestFetchResumesAfterMidStreamFailure(t *testing.T) {
	data, sum := testData(t, 1<<20)
	m := &mirror{data: data, failAfter: 300_000}
	d := newDownloader(t)
	path, err := d.Fetch(t.Context(), Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, m)}})
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	r := m.rangesSeen()
	if len(r) != 2 || r[0] != "" || !strings.HasPrefix(r[1], "bytes=") || r[1] == "bytes=0-" {
		t.Errorf("requests = %q, want a fresh request then a Range resume", r)
	}
}

func TestFetchFailsOverToNextMirror(t *testing.T) {
	data, sum := testData(t, 200_000)
	bad, good := &mirror{status: http.StatusServiceUnavailable}, &mirror{data: data}
	d := newDownloader(t)
	path, err := d.Fetch(t.Context(), Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, bad), serve(t, good)}})
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if len(bad.rangesSeen()) != 1 || len(good.rangesSeen()) != 1 {
		t.Errorf("bad mirror tried %d times, good %d", len(bad.rangesSeen()), len(good.rangesSeen()))
	}
}

func TestFetchResumesFromCheckpointAndDropsLaterBytes(t *testing.T) {
	data, sum := testData(t, 1<<20)
	m := &mirror{data: data}
	d := newDownloader(t)
	tg := Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, m)}}
	// The .part has 512 KiB, but only the first 256 KiB are covered by the
	// checkpoint; the rest is garbage written after it, as after a crash.
	part := append(append([]byte{}, data[:256<<10]...), bytes.Repeat([]byte{0xAA}, 256<<10)...)
	writeCheckpoint(t, d, tg, data, part, 256<<10, tg.Name)

	path, err := d.Fetch(t.Context(), tg)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if r := m.rangesSeen(); len(r) != 1 || r[0] != "bytes=262144-" {
		t.Errorf("requests = %q, want one resume at the checkpoint", r)
	}
}

func TestFetchIgnoresCheckpointForAnotherTarget(t *testing.T) {
	data, sum := testData(t, 1<<20)
	m := &mirror{data: data}
	d := newDownloader(t)
	tg := Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, m)}}
	writeCheckpoint(t, d, tg, data, data[:300_000], 100_000, "other.zim")

	path, err := d.Fetch(t.Context(), tg)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if r := m.rangesSeen(); len(r) != 1 || r[0] != "bytes=300000-" {
		t.Errorf("requests = %q, want the .part rehashed and resumed at its end", r)
	}
}

func TestFetchRestartsWhenRangeIgnored(t *testing.T) {
	data, sum := testData(t, 500_000)
	m := &mirror{data: data, ignoreRange: true}
	d := newDownloader(t)
	tg := Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, m)}}
	if err := os.WriteFile(filepath.Join(d.Dir, "f.zim.part"), data[:200_000], 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := d.Fetch(t.Context(), tg)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
}

func TestFetchChecksumMismatch(t *testing.T) {
	data, _ := testData(t, 100_000)
	wrong := make([]byte, 32)
	d := newDownloader(t)
	_, err := d.Fetch(t.Context(), Target{Name: "f.zim", Size: int64(len(data)), SHA256: wrong, Mirrors: []string{serve(t, &mirror{data: data})}})
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want ErrChecksum", err)
	}
	if _, err := os.Stat(filepath.Join(d.Dir, "f.zim.part")); !errors.Is(err, os.ErrNotExist) {
		t.Error("corrupt .part kept")
	}
}

func TestFetchCancelCheckpointsThenResumes(t *testing.T) {
	data, sum := testData(t, 1<<20)
	m := &mirror{data: data}
	d := newDownloader(t)
	d.Limit = func() float64 { return 1 << 20 } // ~1 s for the whole file
	tg := Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, m)}}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(400*time.Millisecond, cancel)
	if _, err := d.Fetch(ctx, tg); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	b, err := os.ReadFile(filepath.Join(d.Dir, "f.zim.part.state"))
	if err != nil {
		t.Fatal("no checkpoint after cancel:", err)
	}
	var st state
	_ = json.Unmarshal(b, &st)
	fi, _ := os.Stat(filepath.Join(d.Dir, "f.zim.part"))
	if st.Offset <= 0 || st.Offset != fi.Size() {
		t.Fatalf("checkpoint offset %d, .part size %d", st.Offset, fi.Size())
	}

	d.Limit = nil
	path, err := d.Fetch(t.Context(), tg)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	r := m.rangesSeen()
	if want := fmt.Sprintf("bytes=%d-", st.Offset); r[len(r)-1] != want {
		t.Errorf("resume request %q, want %q", r[len(r)-1], want)
	}
}

func TestFetchLogsAFailedCheckpointOnStop(t *testing.T) {
	data, sum := testData(t, 1<<20)
	d := newDownloader(t)
	var logs bytes.Buffer
	d.Log = slog.New(slog.NewTextHandler(&logs, nil))
	d.Limit = func() float64 { return 1 << 20 }
	d.CheckpointEvery = 1 << 30 // only the checkpoint on stop
	// A directory where the checkpoint's temporary file goes makes saving it fail.
	if err := os.MkdirAll(filepath.Join(d.Dir, "f.zim.part.state.tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, &mirror{data: data})}}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	if _, err := d.Fetch(ctx, tg); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if !strings.Contains(logs.String(), "saving the download checkpoint failed") {
		t.Errorf("no warning logged:\n%s", logs.String())
	}
}

func TestFetchGivesUp(t *testing.T) {
	d := newDownloader(t)
	bad := &mirror{status: http.StatusInternalServerError}
	_, err := d.Fetch(t.Context(), Target{Name: "f.zim", Size: 10, SHA256: make([]byte, 32), Mirrors: []string{serve(t, bad)}})
	if err == nil || len(bad.rangesSeen()) != d.Attempts {
		t.Errorf("err = %v after %d attempts, want %d attempts", err, len(bad.rangesSeen()), d.Attempts)
	}
}

func TestFetchWaitsOutQuietHours(t *testing.T) {
	data, sum := testData(t, 100_000)
	d := newDownloader(t)
	start := time.Now()
	end := start.Add(200 * time.Millisecond)
	d.Quiet = func(now time.Time) (bool, time.Time) { return now.Before(end), end }
	path, err := d.Fetch(t.Context(), Target{Name: "f.zim", Size: int64(len(data)), SHA256: sum, Mirrors: []string{serve(t, &mirror{data: data})}})
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, data)
	if time.Since(start) < 200*time.Millisecond {
		t.Error("download didn't wait for quiet hours to end")
	}
}

func TestParseContentRange(t *testing.T) {
	for in, want := range map[string][2]int64{"bytes 10-99/100": {10, 100}, "bytes 0-9/*": {0, -1}} {
		s, total, err := parseContentRange(in)
		if err != nil || s != want[0] || total != want[1] {
			t.Errorf("%q = %d %d %v", in, s, total, err)
		}
	}
	for _, bad := range []string{"", "bytes 1/2", "items 0-1/2"} {
		if _, _, err := parseContentRange(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
