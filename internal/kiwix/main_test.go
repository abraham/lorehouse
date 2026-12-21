// SPDX-License-Identifier: MIT

package kiwix

import (
	"context"
	"crypto/sha1"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestMain lets the test binary stand in for kiwix-serve and kiwix-manage.
func TestMain(m *testing.M) {
	switch os.Getenv("LOREHOUSE_FAKE") {
	case "kiwix-serve":
		fakeServe(os.Args[1:])
	case "kiwix-manage":
		fakeManage(os.Args[1:])
	default:
		os.Exit(m.Run())
	}
}

// fakeServe answers the catalog root, reports how many SIGHUPs it received
// at /kiwix/hups, exits on SIGTERM, and exits with status 3 on its first run
// when FAKE_CRASH_ONCE names a marker file that doesn't exist yet.
func fakeServe(args []string) {
	port, root := "", ""
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "-p":
			port = args[i+1]
		case "-r":
			root = args[i+1]
		}
	}
	var hups atomic.Int32
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGHUP, syscall.SIGTERM)
	mux := http.NewServeMux()
	mux.HandleFunc(root+"/catalog/v2/root.xml", func(w http.ResponseWriter, _ *http.Request) {
		if os.Getenv("FAKE_NEVER_READY") != "" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("<feed/>"))
	})
	mux.HandleFunc(root+"/hups", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, hups.Load()) })
	// After the first SIGHUP the catalog lists one collection, so HasCollection can be tested.
	mux.HandleFunc(root+"/catalog/v2/entries", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom">`)
		if hups.Load() > 0 {
			_, _ = fmt.Fprintf(w, `<entry><link type="text/html" href="%s/content/collection_2026-01"/></entry>`, root)
		}
		_, _ = fmt.Fprint(w, `</feed>`)
	})
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(2)
	}
	go func() { _ = http.Serve(ln, mux) }()
	fmt.Println("fake kiwix-serve listening")
	if marker := os.Getenv("FAKE_CRASH_ONCE"); marker != "" {
		if _, err := os.Stat(marker); err != nil {
			_ = os.WriteFile(marker, nil, 0o644)
			time.Sleep(300 * time.Millisecond)
			os.Exit(3)
		}
	}
	for s := range sig {
		if s == syscall.SIGTERM {
			os.Exit(0)
		}
		hups.Add(1)
	}
}

// fakeManage implements "LIB add PATH" and "LIB remove ID" like kiwix-manage,
// storing paths relative to the library's directory.
func fakeManage(args []string) {
	if len(args) != 3 {
		os.Exit(2)
	}
	libPath, cmd, arg := args[0], args[1], args[2]
	lib, err := ReadLibrary(libPath)
	if err != nil {
		fmt.Println("Cannot read the library", libPath)
		os.Exit(1)
	}
	dir := filepath.Dir(libPath)
	for i := range lib.Collections {
		lib.Collections[i].Path, _ = filepath.Rel(dir, lib.Collections[i].Path)
	}
	switch cmd {
	case "add":
		if filepath.Ext(arg) != ".zim" || filepath.Base(arg) == "corrupt.zim" {
			fmt.Println("Cannot add ZIM", arg, "to the library.")
			os.Exit(1)
		}
		rel, _ := filepath.Rel(dir, arg)
		lib.Collections = append(lib.Collections, Collection{ID: fmt.Sprintf("%x", sha1.Sum([]byte(arg))), Path: rel})
	case "remove":
		lib.Collections = slices.DeleteFunc(lib.Collections, func(b Collection) bool { return b.ID == arg })
	default:
		os.Exit(2)
	}
	b, _ := xml.Marshal(struct {
		XMLName xml.Name `xml:"library"`
		*Library
	}{Library: lib})
	if err := os.WriteFile(libPath, b, 0o644); err != nil {
		os.Exit(1)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

func fakeBin(t *testing.T, which string) string {
	t.Helper()
	t.Setenv("LOREHOUSE_FAKE", which)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func itoa(n int) string { return strconv.Itoa(n) }
