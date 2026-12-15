// SPDX-License-Identifier: Apache-2.0
// The recorder proxy's circuit breaker. This file never dials: the
// dial itself stays in proxy.go, the only file the outbound guard
// exempts.
package recording

import (
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// breaker is a closed/open/half_open circuit breaker with a lazy
// single probe. A failure is a dial error or an upstream idle
// timeout; the failure run ends on a connection's first received
// upstream frame, so a dial alone ends nothing: a silent upstream
// times out even after its dial succeeded, and sequential silent
// exchanges count the same as concurrent ones. While open, the
// proxy closes accepted client connections at once instead of
// dialing. A threshold of zero disables it.
type breaker struct {
	threshold int
	cooldown  time.Duration
	now       func() time.Time
	log       *oplog.Logger

	mu       sync.Mutex
	st       string // closed, open or half_open
	failures int
	opened   time.Time
	probe    bool // a half_open probe is in flight
}

// newBreaker builds a breaker of threshold consecutive failures with
// the cooldown before the half-open probe. now drives the cooldown;
// log receives every transition (nil is silent).
func newBreaker(threshold int, cooldown time.Duration, now func() time.Time, log *oplog.Logger) *breaker {
	return &breaker{threshold: threshold, cooldown: cooldown, now: now, log: log, st: "closed"}
}

// allow reports whether one client connection may be dialed through.
// The open state turns half_open lazily once the cooldown elapses,
// and that first allow() is the single probe; further connections
// wait until the probe resolves.
func (b *breaker) allow() bool {
	if b == nil || b.threshold <= 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.st {
	case "closed":
		return true
	case "open":
		if b.now().Sub(b.opened) < b.cooldown {
			return false
		}
		b.transition("half_open")
		b.probe = true
		return true
	default: // half_open
		if b.probe {
			return false
		}
		b.probe = true
		return true
	}
}

// dialOK records an established dial: a successful probe recovers,
// closing the breaker with a fresh failure run. A dial in the
// closed state does not touch the counter: the dial says nothing
// about the upstream's health, so the next silent exchange still
// counts against the same run.
func (b *breaker) dialOK() {
	if b == nil || b.threshold <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.st == "half_open" {
		b.probe = false
		b.failures = 0
		b.transition("closed")
	}
}

// upstreamFrame records a received upstream frame: the first one on
// a connection ends the failure run.
func (b *breaker) upstreamFrame() {
	if b == nil || b.threshold <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
}

// dialFail records a dial error; upstreamTimeout records an upstream
// idle timeout. Both are failures.
func (b *breaker) dialFail()        { b.fail() }
func (b *breaker) upstreamTimeout() { b.fail() }

func (b *breaker) fail() {
	if b == nil || b.threshold <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	if b.st == "half_open" {
		b.probe = false
		b.transition("open")
		return
	}
	if b.st == "closed" && b.failures >= b.threshold {
		b.transition("open")
	}
}

// state is the current state name.
func (b *breaker) state() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.st
}

// transition moves state, stamps the open time and logs the
// breaker_state event. The caller holds the lock.
func (b *breaker) transition(to string) {
	from := b.st
	b.st = to
	if to == "open" {
		b.opened = b.now()
	}
	level := "info"
	if to == "open" {
		level = "warn"
	}
	b.log.Log(level, "breaker_state", map[string]any{"from": from, "to": to})
}
