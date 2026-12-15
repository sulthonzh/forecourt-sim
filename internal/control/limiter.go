// SPDX-License-Identifier: Apache-2.0
package control

import (
	"sync"
	"time"
)

// The limiter's shape: one token bucket per connection of rate
// tokens refilling rate per second, one global bucket of ten times
// that, and a bounded key table. The buckets run on the wall clock,
// which is injectable (the virtual clock stands still in manual
// mode).
const (
	// tableCap is how many per-connection buckets the table holds.
	tableCap = 4096
	// sweepIdle is how long a key goes unused before the sweep may
	// drop it.
	sweepIdle = 60 * time.Second
)

// Limiter bounds the control plane request rate: token buckets keyed
// by the peer address (one TCP connection). It is the abuse bound of
// an unauthenticated plane, not access control. A rate of zero
// admits everything.
type Limiter struct {
	rate int
	now  func() time.Time

	mu      sync.Mutex
	global  bucket
	entries map[string]*entry
}

// entry is one connection's bucket and its last use.
type entry struct {
	b    bucket
	last time.Time
}

// bucket is a token bucket whose capacity equals its refill rate, so
// the burst equals the sustained rate.
type bucket struct {
	tokens float64
	last   time.Time
}

// NewLimiter builds a limiter admitting rate requests per second per
// connection (burst rate) and ten times that across the plane. A
// rate of zero disables it; now must never go backwards.
func NewLimiter(rate int, now func() time.Time) *Limiter {
	return &Limiter{rate: rate, now: now, entries: map[string]*entry{}}
}

// Allow reports whether one request of key passes and, when it does
// not, how long until the next token. A request takes one token from
// the global bucket and, when the key holds a table slot, one from
// its own bucket. Past the table cap new keys are judged by the
// global bucket alone; idle keys are swept so the cap frees up.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	if l == nil || l.rate <= 0 {
		return true, 0
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.global.refill(10*l.rate, now)
	e := l.entries[key]
	if e == nil {
		if len(l.entries) >= tableCap {
			l.sweep(now)
		}
		if len(l.entries) < tableCap {
			e = &entry{b: bucket{tokens: float64(l.rate), last: now}, last: now}
			l.entries[key] = e
		}
	}
	if e != nil {
		e.b.refill(l.rate, now)
		e.last = now
	}
	wait := l.global.wait(10 * l.rate)
	if e != nil {
		if w := e.b.wait(l.rate); w > wait {
			wait = w
		}
	}
	if wait > 0 {
		return false, wait
	}
	l.global.take()
	if e != nil {
		e.b.take()
	}
	return true, 0
}

// sweep drops entries unused for sweepIdle or longer.
func (l *Limiter) sweep(now time.Time) {
	for k, e := range l.entries {
		if now.Sub(e.last) >= sweepIdle {
			delete(l.entries, k)
		}
	}
}

// refill adds the elapsed time's tokens, capped at the capacity.
func (b *bucket) refill(rate int, now time.Time) {
	elapsed := now.Sub(b.last)
	if elapsed <= 0 {
		return
	}
	b.tokens += elapsed.Seconds() * float64(rate)
	if b.tokens > float64(rate) {
		b.tokens = float64(rate)
	}
	b.last = now
}

// take removes one token.
func (b *bucket) take() { b.tokens-- }

// wait is how long until the next token (zero when one is there).
func (b *bucket) wait(rate int) time.Duration {
	if b.tokens >= 1 {
		return 0
	}
	return time.Duration((1 - b.tokens) / float64(rate) * float64(time.Second))
}
