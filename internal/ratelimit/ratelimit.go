// SPDX-License-Identifier: MIT

// Package ratelimit provides per-IP token buckets kept in a bounded LRU.
package ratelimit

import (
	"container/list"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

type Limiter struct {
	limit rate.Limit
	burst int
	max   int

	mu  sync.Mutex
	lru *list.List // front = most recently used
	m   map[netip.Addr]*list.Element
}

type entry struct {
	ip  netip.Addr
	lim *rate.Limiter
}

// New allows perMinute requests per IP with the given burst, tracking at most
// maxIPs addresses; the least recently seen address is forgotten first.
func New(perMinute, burst, maxIPs int) *Limiter {
	return &Limiter{
		limit: rate.Limit(float64(perMinute) / 60),
		burst: max(1, burst),
		max:   max(1, maxIPs),
		lru:   list.New(),
		m:     map[netip.Addr]*list.Element{},
	}
}

// bucketKey groups IPv6 clients by /64, the block one subscriber typically
// controls, so rotating addresses within it doesn't escape the limit.
func bucketKey(ip netip.Addr) netip.Addr {
	ip = ip.Unmap()
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	return ip
}

// Allow reports whether ip may proceed now and, if not, how long to wait.
func (l *Limiter) Allow(ip netip.Addr) (bool, time.Duration) {
	ip = bucketKey(ip)
	l.mu.Lock()
	el, ok := l.m[ip]
	if ok {
		l.lru.MoveToFront(el)
	} else {
		el = l.lru.PushFront(&entry{ip: ip, lim: rate.NewLimiter(l.limit, l.burst)})
		l.m[ip] = el
		if l.lru.Len() > l.max {
			old := l.lru.Back()
			l.lru.Remove(old)
			delete(l.m, old.Value.(*entry).ip)
		}
	}
	lim := el.Value.(*entry).lim
	l.mu.Unlock()

	now := time.Now()
	r := lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lru.Len()
}
