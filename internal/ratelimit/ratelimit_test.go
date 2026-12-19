// SPDX-License-Identifier: MIT

package ratelimit

import (
	"net/netip"
	"testing"
	"time"
)

func TestPerIPIsolation(t *testing.T) {
	l := New(60, 2, 100)
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	for i := range 2 {
		if ok, _ := l.Allow(a); !ok {
			t.Fatalf("request %d from a should pass (burst 2)", i)
		}
	}
	ok, wait := l.Allow(a)
	if ok {
		t.Fatal("third request from a should be limited")
	}
	if wait <= 0 || wait > time.Second {
		t.Errorf("retry after = %s, want (0, 1s] at 60/min", wait)
	}
	if ok, _ := l.Allow(b); !ok {
		t.Error("b must have its own bucket")
	}
}

func TestLRUBound(t *testing.T) {
	l := New(60, 1, 2)
	a, b, c := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2"), netip.MustParseAddr("192.0.2.3")
	l.Allow(a)
	l.Allow(b)
	l.Allow(c) // evicts a
	if l.Len() != 2 {
		t.Fatalf("Len = %d, want 2", l.Len())
	}
	if ok, _ := l.Allow(a); !ok {
		t.Error("evicted address starts with a fresh bucket")
	}
	if ok, _ := l.Allow(c); ok {
		t.Error("c is still tracked and exhausted")
	}
}

func TestIPv6GroupedBy64(t *testing.T) {
	l := New(60, 1, 100)
	if ok, _ := l.Allow(netip.MustParseAddr("2001:db8:1:2::1")); !ok {
		t.Fatal("first request should pass")
	}
	if ok, _ := l.Allow(netip.MustParseAddr("2001:db8:1:2:ffff::9")); ok {
		t.Error("another address in the same /64 must share the bucket")
	}
	if ok, _ := l.Allow(netip.MustParseAddr("2001:db8:1:3::1")); !ok {
		t.Error("a different /64 gets its own bucket")
	}
	if ok, _ := l.Allow(netip.MustParseAddr("::ffff:192.0.2.7")); !ok {
		t.Error("IPv4-mapped addresses are keyed as IPv4")
	}
	if ok, _ := l.Allow(netip.MustParseAddr("192.0.2.7")); ok {
		t.Error("192.0.2.7 and ::ffff:192.0.2.7 must share a bucket")
	}
}
