// SPDX-License-Identifier: MIT

// Command fakeoidc runs the test OIDC provider for browser tests
// (scripts/e2e.sh). It is never part of the image. Sign in as ada (in
// admins) or bob (no groups); the client is lorehouse / test-secret.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/abraham/lorehouse/internal/auth/authtest"
)

func main() {
	addr := flag.String("addr", ":18081", "listen address")
	issuer := flag.String("issuer", "http://127.0.0.1:18081", "issuer URL, as browsers and Lorehouse reach it")
	flag.Parse()
	p, err := authtest.Serve(context.Background(), *addr, *issuer, map[string]authtest.Grant{
		"ada": {Sub: "ada", Email: "ada@example.com", Name: "Ada Lovelace", Groups: []string{"admins"}},
		"bob": {Sub: "bob", Email: "bob@example.com", Name: "Bob", Groups: []string{}},
	})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("fake OIDC provider %s listening on %s", p.URL, *addr)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	p.Close()
}
