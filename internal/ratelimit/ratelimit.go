// SPDX-License-Identifier: MIT

// Package ratelimit provides token buckets per key (a client IP, a user ID),
// kept in a bounded LRU so memory stays fixed however many keys there are.
package ratelimit

import (
	"container/list"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Limiter allows each key perMinute requests, with a burst. The least
// recently seen key is forgotten first; it starts again with a full bucket.
type Limiter[K comparable] struct {
	limit rate.Limit
	burst int
	max   int

	mu  sync.Mutex
	lru *list.List // of *entry[K]; front = most recently used
	m   map[K]*list.Element
}

type entry[K comparable] struct {
	key K
	lim *rate.Limiter
}

// New allows perMinute requests per key with the given burst, tracking at
// most maxKeys keys.
func New[K comparable](perMinute, burst, maxKeys int) *Limiter[K] {
	return &Limiter[K]{
		limit: rate.Limit(float64(perMinute) / 60),
		burst: max(1, burst),
		max:   max(1, maxKeys),
		lru:   list.New(),
		m:     map[K]*list.Element{},
	}
}

// Allow reports whether key may proceed now and, if not, how long to wait.
func (l *Limiter[K]) Allow(key K) (bool, time.Duration) {
	l.mu.Lock()
	el, ok := l.m[key]
	if ok {
		l.lru.MoveToFront(el)
	} else {
		el = l.lru.PushFront(&entry[K]{key: key, lim: rate.NewLimiter(l.limit, l.burst)})
		l.m[key] = el
		if l.lru.Len() > l.max {
			old := l.lru.Back()
			l.lru.Remove(old)
			delete(l.m, old.Value.(*entry[K]).key)
		}
	}
	lim := el.Value.(*entry[K]).lim
	l.mu.Unlock()

	now := time.Now()
	r := lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

// Len is the number of keys tracked.
func (l *Limiter[K]) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lru.Len()
}

// IP limits per client IP, grouping IPv6 clients by /64 (see Key).
type IP struct{ keys *Limiter[netip.Addr] }

// NewIP allows perMinute requests per client with the given burst, tracking
// at most maxIPs clients.
func NewIP(perMinute, burst, maxIPs int) *IP {
	return &IP{keys: New[netip.Addr](perMinute, burst, maxIPs)}
}

// Allow reports whether ip may proceed now and, if not, how long to wait.
func (l *IP) Allow(ip netip.Addr) (bool, time.Duration) { return l.keys.Allow(Key(ip)) }

// Len is the number of clients tracked.
func (l *IP) Len() int { return l.keys.Len() }

// Key groups IPv6 clients by /64, the block one subscriber typically
// controls, so rotating addresses within it doesn't escape the limit.
func Key(ip netip.Addr) netip.Addr {
	ip = ip.Unmap()
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	return ip
}
