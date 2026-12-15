// SPDX-License-Identifier: Apache-2.0
package clock

import (
	"sync"
	"testing"
	"time"
)

func epoch() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func TestTimerOrder(t *testing.T) {
	c := New(epoch(), 1)
	var fired []int
	c.After(5, func() { fired = append(fired, 5) })
	c.After(3, func() { fired = append(fired, 3) })
	c.After(7, func() { fired = append(fired, 7) })
	if err := c.Advance(10); err != nil {
		t.Fatal(err)
	}
	if len(fired) != 3 || fired[0] != 3 || fired[1] != 5 || fired[2] != 7 {
		t.Fatalf("want fire order 3, 5, 7, got %v", fired)
	}
}

func TestTieBreakInsertionOrder(t *testing.T) {
	c := New(epoch(), 1)
	var fired []string
	c.After(5, func() { fired = append(fired, "B") })
	c.After(5, func() { fired = append(fired, "A") })
	if err := c.Advance(5); err != nil {
		t.Fatal(err)
	}
	if len(fired) != 2 || fired[0] != "B" || fired[1] != "A" {
		t.Fatalf("want insertion order B then A, got %v", fired)
	}
}

func TestNowAfterAdvance(t *testing.T) {
	c := New(epoch(), 1)
	if err := c.Advance(1500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2027, 1, 1, 0, 0, 1, int(500*time.Millisecond), time.UTC)
	if !c.Now().Equal(want) {
		t.Fatalf("want now %s, got %s", want, c.Now())
	}
	if c.Nanos() != 1500000000 {
		t.Fatalf("want nanos 1500000000, got %d", c.Nanos())
	}
}

func TestNoTimeTravel(t *testing.T) {
	c := New(epoch(), 1)
	if err := c.Advance(-1); err == nil {
		t.Fatal("want an error for a negative advance")
	}
	if c.Nanos() != 0 {
		t.Fatalf("clock must not move: %d", c.Nanos())
	}
}

func TestCancelStopsTimer(t *testing.T) {
	c := New(epoch(), 1)
	fired := false
	cancel := c.After(5, func() { fired = true })
	cancel()
	if err := c.Advance(10); err != nil {
		t.Fatal(err)
	}
	if fired {
		t.Fatal("cancelled timer fired")
	}
}

func TestTickRepeats(t *testing.T) {
	c := New(epoch(), 1)
	n := 0
	stop := c.Tick(100, func() { n++ })
	if err := c.Advance(450); err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("want 4 ticks by 450 ms, got %d", n)
	}
	stop()
	if err := c.Advance(100); err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("cancelled tick still fired: %d", n)
	}
}

func TestRngDeterminism(t *testing.T) {
	a, b := NewRng(2027), NewRng(2027)
	for i := 0; i < 10; i++ {
		if a.Next() != b.Next() {
			t.Fatalf("draw %d differs between equal seeds", i)
		}
	}
}

func TestRngSeparation(t *testing.T) {
	a, b := NewRng(2027), NewRng(2028)
	same := true
	for i := 0; i < 10; i++ {
		if a.Next() != b.Next() {
			same = false
			break
		}
	}
	if same {
		t.Fatal("different seeds produced identical sequences")
	}
}

func TestRngBounds(t *testing.T) {
	r := NewRng(2027)
	for i := 0; i < 1000; i++ {
		if v := r.Intn(41); v < 0 || v > 40 {
			t.Fatalf("Intn(41) out of range: %d", v)
		}
	}
}

func TestRngSnapshot(t *testing.T) {
	r := NewRng(2027)
	for i := 0; i < 5; i++ {
		r.Next()
	}
	state := r.State()
	var want [3]uint64
	for i := 0; i < 3; i++ {
		want[i] = r.Next()
	}
	for i := 0; i < 7; i++ {
		r.Next()
	}
	r.SetState(state)
	for i := 0; i < 3; i++ {
		if got := r.Next(); got != want[i] {
			t.Fatalf("restored draw %d: want %d, got %d", i, want[i], got)
		}
	}
}

// TestAfterFromTwoGoroutinesWithAdvance arms timers from two
// goroutines while another advances the clock. Under -race it fails
// on any unsynchronized access to the timer heap or the nanos
// counter; the assertions also catch a lost or doubled timer.
func TestAfterFromTwoGoroutinesWithAdvance(t *testing.T) {
	c := New(epoch(), 1)
	const perGoroutine = 100
	fired := make(chan int, 2*perGoroutine)
	var arm sync.WaitGroup
	arm.Add(2)
	for g := 0; g < 2; g++ {
		go func(g int) {
			defer arm.Done()
			for i := 0; i < perGoroutine; i++ {
				n := g*perGoroutine + i
				c.After(time.Duration(n)*time.Millisecond, func() { fired <- n })
			}
		}(g)
	}
	var adv sync.WaitGroup
	adv.Add(1)
	go func() {
		defer adv.Done()
		for i := 0; i < 2*perGoroutine; i++ {
			if err := c.Advance(time.Millisecond); err != nil {
				t.Errorf("advance %d: %v", i, err)
				return
			}
		}
	}()
	arm.Wait()
	adv.Wait()
	// one final sweep past every possible due time so the count is
	// deterministic no matter how the arming interleaved
	if err := c.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	close(fired)
	seen := map[int]bool{}
	for n := range fired {
		if seen[n] {
			t.Fatalf("timer %d fired twice", n)
		}
		seen[n] = true
	}
	if len(seen) != 2*perGoroutine {
		t.Fatalf("want %d distinct timers fired, got %d", 2*perGoroutine, len(seen))
	}
}
