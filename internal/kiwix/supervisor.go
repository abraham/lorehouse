// SPDX-License-Identifier: MIT

package kiwix

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Root is the URL prefix kiwix-serve serves under (-r). Every link it
// generates includes it, so the proxy forwards paths unchanged.
const Root = "/kiwix"

// Supervisor runs kiwix-serve as a child process and restarts it when it exits.
type Supervisor struct {
	Bin         string
	Library     string
	Port        int
	Threads     int
	SearchLimit int
	Log         *slog.Logger

	// OnState is called with true once kiwix-serve answers, and false when it exits.
	OnState func(up bool)
	// OnRestart is called each time kiwix-serve exits unexpectedly.
	OnRestart func()

	// Timings; zero means the default.
	ReadyTimeout time.Duration
	StopTimeout  time.Duration
	MinBackoff   time.Duration
	MaxBackoff   time.Duration

	mu        sync.Mutex
	proc      *os.Process
	ready     atomic.Bool
	apiOnce   sync.Once
	apiClient *Client
}

// Client is a client for this kiwix-serve.
func (s *Supervisor) Client() *Client {
	s.apiOnce.Do(func() { s.apiClient = NewClient(s.Addr(), nil) })
	return s.apiClient
}

func (s *Supervisor) Addr() string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)) }

func (s *Supervisor) Ready() bool { return s.ready.Load() }

func (s *Supervisor) args() []string {
	// No -M: the library is reloaded only on SIGHUP, after kiwix-manage has
	// finished writing. No -z: aliases are resolved by Catalog. -a makes
	// kiwix-serve exit if Lorehouse dies.
	return []string{
		"--library", s.Library,
		"-b",
		"-r", Root,
		"-t", strconv.Itoa(s.Threads),
		"-s", strconv.Itoa(s.SearchLimit),
		"-i", "127.0.0.1",
		"-p", strconv.Itoa(s.Port),
		"-a", strconv.Itoa(os.Getpid()),
	}
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Run keeps kiwix-serve running until ctx is cancelled, then stops it with
// SIGTERM (SIGKILL after StopTimeout).
func (s *Supervisor) Run(ctx context.Context) error {
	minB, maxB := or(s.MinBackoff, 500*time.Millisecond), or(s.MaxBackoff, 30*time.Second)
	backoff := minB
	for {
		started := time.Now()
		// Not CommandContext, which would SIGKILL it when ctx ends: stop sends
		// SIGTERM first and kills it only after StopTimeout.
		cmd := exec.Command(s.Bin, s.args()...) //nolint:noctx // stopped by stop, not ctx
		cmd.Stdout = &logWriter{log: s.Log}
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			s.Log.Error("kiwix-serve failed to start", "err", err)
		} else {
			s.setProc(cmd.Process)
			s.Log.Info("kiwix-serve started", "pid", cmd.Process.Pid, "addr", s.Addr())
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			readyCtx, cancelReady := context.WithCancel(ctx)
			readyDone := make(chan struct{})
			go func() {
				defer close(readyDone)
				s.awaitReady(readyCtx, cmd.Process)
			}()
			// The readiness goroutine must finish before the state is marked
			// down, or a late "ready" could outlive the process.
			stopReady := func() {
				cancelReady()
				<-readyDone
			}

			select {
			case <-ctx.Done():
				stopReady()
				s.stop(cmd.Process, exited)
				return nil
			case err := <-exited:
				stopReady()
				s.setProc(nil)
				s.setReady(false)
				s.Log.Error("kiwix-serve exited", "err", err, "uptime", time.Since(started).Round(time.Second))
				if s.OnRestart != nil {
					s.OnRestart()
				}
			}
		}
		if time.Since(started) > time.Minute {
			backoff = minB
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxB)
	}
}

func (s *Supervisor) stop(p *os.Process, exited <-chan error) {
	s.setReady(false)
	_ = p.Signal(syscall.SIGTERM)
	var err error
	select {
	case err = <-exited:
	case <-time.After(or(s.StopTimeout, 10*time.Second)):
		s.Log.Warn("kiwix-serve ignored SIGTERM, killing")
		_ = p.Kill()
		err = <-exited
	}
	s.setProc(nil)
	s.Log.Info("kiwix-serve stopped", "exit", err)
}

func (s *Supervisor) setProc(p *os.Process) {
	s.mu.Lock()
	s.proc = p
	s.mu.Unlock()
}

func (s *Supervisor) setReady(up bool) {
	if s.ready.Swap(up) != up && s.OnState != nil {
		s.OnState(up)
	}
}

// awaitReady marks kiwix-serve ready once it answers. If it never does within
// ReadyTimeout, it kills the process so Run's backoff loop restarts it.
func (s *Supervisor) awaitReady(ctx context.Context, p *os.Process) {
	deadline := time.Now().Add(or(s.ReadyTimeout, 2*time.Minute))
	for time.Now().Before(deadline) {
		if s.probe(ctx) && ctx.Err() == nil {
			s.setReady(true)
			s.Log.Info("kiwix-serve ready")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	if ctx.Err() == nil {
		s.Log.Error("kiwix-serve did not become ready, killing it", "timeout", or(s.ReadyTimeout, 2*time.Minute))
		_ = p.Kill()
	}
}

// probe reports whether kiwix-serve answers yet.
func (s *Supervisor) probe(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.Client().Up(ctx)
}

// HasCollection reports whether kiwix-serve's catalog lists the collection with this URL
// name, i.e. whether a reload has taken effect.
func (s *Supervisor) HasCollection(ctx context.Context, urlName string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.Client().HasCollection(ctx, urlName)
}

// ErrNotRunning is returned by Reload when kiwix-serve isn't running.
var ErrNotRunning = errors.New("kiwix: kiwix-serve is not running")

// Reload sends SIGHUP so kiwix-serve rereads library.xml, then polls done
// until it reports the expected change is visible, or ctx expires. While
// kiwix-serve starts, it waits: a SIGHUP before its handler is set kills it.
func (s *Supervisor) Reload(ctx context.Context, done func(context.Context) bool) error {
	var p *os.Process
	for {
		s.mu.Lock()
		p = s.proc
		s.mu.Unlock()
		if p == nil {
			return ErrNotRunning
		}
		if s.Ready() {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("kiwix: kiwix-serve isn't ready to reload: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := p.Signal(syscall.SIGHUP); err != nil {
		return fmt.Errorf("kiwix: SIGHUP: %w", err)
	}
	for {
		if done == nil || done(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("kiwix: reload not visible: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// logWriter forwards kiwix-serve's output to slog, one record per line. A
// line longer than maxLogLine is logged in pieces, so output without
// newlines can't grow the buffer without bound.
type logWriter struct {
	log *slog.Logger
	buf []byte
}

const maxLogLine = 8 << 10

func (w *logWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		var line []byte
		if i := bytes.IndexByte(w.buf[:min(len(w.buf), maxLogLine)], '\n'); i >= 0 {
			line, w.buf = w.buf[:i], w.buf[i+1:]
		} else if len(w.buf) >= maxLogLine {
			line, w.buf = w.buf[:maxLogLine], w.buf[maxLogLine:]
		} else {
			return len(p), nil
		}
		if line = bytes.TrimSpace(line); len(line) > 0 {
			w.log.Info(string(line), "component", "kiwix-serve")
		}
	}
}
