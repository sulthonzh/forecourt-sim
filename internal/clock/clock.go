// SPDX-License-Identifier: Apache-2.0
// Package clock holds the virtual clock (monotonic virtual nanos over
// an epoch, with a deterministic timer heap) and the seeded splitmix64
// generator that drives flow-rate jitter.
package clock

import (
	"container/heap"
	"fmt"
	"sync"
	"time"
)

type timer struct {
	due  int64
	seq  uint64
	dead bool
	fn   func()
}

type timerHeap []*timer

func (h timerHeap) Len() int { return len(h) }
func (h timerHeap) Less(i, j int) bool {
	if h[i].due != h[j].due {
		return h[i].due < h[j].due
	}
	return h[i].seq < h[j].seq
}
func (h timerHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *timerHeap) Push(x any)   { *h = append(*h, x.(*timer)) }
func (h *timerHeap) Pop() any     { old := *h; n := len(old); t := old[n-1]; *h = old[:n-1]; return t }

// Clock is the virtual clock of one station process. Advance is the
// only way time moves; timers fire in (due time, insertion order),
// which is what makes replays deterministic. Every method takes the
// clock mutex. Timer callbacks run OUTSIDE the lock: Advance pops the
// due timers under the lock, releases it, calls the callback and
// takes the lock again, so a callback that re-arms through After or
// Tick cannot deadlock. Under concurrent use every timer still fires
// exactly once in due order; the single-threaded manual-clock schedule
// stays deterministic for replays.
type Clock struct {
	mu     sync.Mutex
	epoch  time.Time
	nanos  int64
	timers timerHeap
	seq    uint64
	rng    *Rng
}

// New returns a clock anchored at epoch with a seeded generator.
func New(epoch time.Time, seed int64) *Clock {
	c := &Clock{epoch: epoch}
	c.rng = NewRng(seed)
	return c
}

// Rng is the station's seeded generator (flow-rate jitter only).
func (c *Clock) Rng() *Rng { return c.rng }

// Now is the current virtual wall time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch.Add(time.Duration(c.nanos))
}

// Restore sets the virtual nanos and the rng state (snapshot
// restore). Pending timers are dropped: the owner components re-arm
// them from the snapshot.
func (c *Clock) Restore(nanos int64, rng uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timers = nil
	c.nanos = nanos
	c.rng.SetState(rng)
}

// Nanos is the monotonic virtual nanosecond count.
func (c *Clock) Nanos() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nanos
}

// Epoch is the anchor the nanos count is measured from.
func (c *Clock) Epoch() time.Time { return c.epoch }

// Advance moves the clock forward and fires every timer due at or
// before the new instant, in (due, insertion) order. Each timer fires
// with the clock momentarily at its own due time, so ticks keep their
// grid; afterwards the clock sits at the target. Negative advances are
// refused: there is no time travel.
func (c *Clock) Advance(d time.Duration) error {
	if d < 0 {
		return fmt.Errorf("clock: cannot advance backwards by %s", d)
	}
	c.mu.Lock()
	target := c.nanos + int64(d)
	for len(c.timers) > 0 && c.timers[0].due <= target {
		t := heap.Pop(&c.timers).(*timer)
		c.nanos = t.due
		fn, dead := t.fn, t.dead
		c.mu.Unlock()
		if !dead && fn != nil {
			fn()
		}
		c.mu.Lock()
	}
	c.nanos = target
	c.mu.Unlock()
	return nil
}

// After schedules fn once, d virtual time from now; the returned
// function cancels it.
func (c *Clock) After(d time.Duration, fn func()) func() {
	c.mu.Lock()
	c.seq++
	t := &timer{due: c.nanos + int64(d), seq: c.seq, fn: fn}
	heap.Push(&c.timers, t)
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		t.dead = true
		c.mu.Unlock()
	}
}

// Tick schedules fn every period of virtual time; the returned
// function stops the repetition. The next tick is armed only after fn
// returns, so replays keep the same schedule.
func (c *Clock) Tick(period time.Duration, fn func()) func() {
	stopped := false
	var schedule func()
	schedule = func() {
		c.mu.Lock()
		c.seq++
		t := &timer{due: c.nanos + int64(period), seq: c.seq}
		t.fn = func() {
			c.mu.Lock()
			if t.dead || stopped {
				c.mu.Unlock()
				return
			}
			c.mu.Unlock()
			fn()
			schedule()
		}
		heap.Push(&c.timers, t)
		c.mu.Unlock()
	}
	schedule()
	return func() {
		c.mu.Lock()
		stopped = true
		c.mu.Unlock()
	}
}

// Rng is a splitmix64 generator (the constants are the standard ones).
// Intn is defined as Next modulo n: biased, but documented and fully
// deterministic, which is what replay needs.
type Rng struct{ state uint64 }

// NewRng seeds the generator with an int64 seed.
func NewRng(seed int64) *Rng { return &Rng{state: uint64(seed)} }

// Next returns the next raw uint64.
func (r *Rng) Next() uint64 {
	r.state += 0x9E3779B97F4A7C15
	z := r.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

// Intn returns a value in [0, n) by modulo (documented, deterministic).
func (r *Rng) Intn(n int) int { return int(r.Next() % uint64(n)) }

// State snapshots the generator.
func (r *Rng) State() uint64 { return r.state }

// SetState restores a snapshot.
func (r *Rng) SetState(state uint64) { r.state = state }
