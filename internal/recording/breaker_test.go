// SPDX-License-Identifier: Apache-2.0
package recording

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// newBreakerClock returns a wall-clock stub: the pointer advances
// the time the breaker reads.
func newBreakerClock() (*time.Time, func() time.Time) {
	t0 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return &t0, func() time.Time { return t0 }
}

// TestBreakerOpensShedsProbesAndRecovers: consecutive failures open
// the breaker, it sheds while open, turns half_open lazily after the
// cooldown with a single probe, reopens when the probe fails and
// recovers when it succeeds.
func TestBreakerOpensShedsProbesAndRecovers(t *testing.T) {
	now, tick := newBreakerClock()
	b := newBreaker(2, 30*time.Second, tick, nil)
	if b.state() != "closed" {
		t.Fatalf("the breaker starts closed, got %s", b.state())
	}
	if !b.allow() {
		t.Fatal("a closed breaker admits")
	}
	b.dialOK()
	b.dialFail()
	if b.state() != "closed" {
		t.Fatalf("one failure below the threshold stays closed, got %s", b.state())
	}
	b.dialFail()
	if b.state() != "open" {
		t.Fatalf("two consecutive failures must open, got %s", b.state())
	}
	if b.allow() {
		t.Fatal("an open breaker sheds")
	}
	if b.allow() {
		t.Fatal("an open breaker sheds again")
	}
	*now = now.Add(30 * time.Second)
	if !b.allow() {
		t.Fatal("after the cooldown one probe is admitted")
	}
	if b.allow() {
		t.Fatal("the half-open probe is single")
	}
	b.dialFail()
	if b.state() != "open" {
		t.Fatalf("a failed probe must reopen, got %s", b.state())
	}
	if b.allow() {
		t.Fatal("the reopened breaker sheds")
	}
	*now = now.Add(30 * time.Second)
	if !b.allow() {
		t.Fatal("the second cooldown admits the next probe")
	}
	b.dialOK()
	if b.state() != "closed" {
		t.Fatalf("a successful probe must recover, got %s", b.state())
	}
	if !b.allow() {
		t.Fatal("a recovered breaker admits")
	}
}

// TestBreakerCountsUpstreamTimeouts: an upstream idle timeout counts
// as a failure.
func TestBreakerCountsUpstreamTimeouts(t *testing.T) {
	_, tick := newBreakerClock()
	b := newBreaker(2, time.Second, tick, nil)
	b.upstreamTimeout()
	b.upstreamTimeout()
	if b.state() != "open" {
		t.Fatalf("two upstream timeouts must open, got %s", b.state())
	}
}

// TestBreakerDisabledAtThresholdZero: threshold zero never opens and
// never sheds.
func TestBreakerDisabledAtThresholdZero(t *testing.T) {
	_, tick := newBreakerClock()
	b := newBreaker(0, time.Second, tick, nil)
	for i := 0; i < 100; i++ {
		b.dialFail()
		if !b.allow() {
			t.Fatalf("threshold zero never sheds, request %d", i+1)
		}
	}
	if b.state() != "closed" {
		t.Fatalf("threshold zero never opens, got %s", b.state())
	}
}

// TestBreakerLogsTransitions: every state change writes one
// breaker_state line with the from and to states.
func TestBreakerLogsTransitions(t *testing.T) {
	now, tick := newBreakerClock()
	var buf bytes.Buffer
	b := newBreaker(1, time.Second, tick, oplog.New(&buf))
	b.dialFail() // closed to open
	*now = now.Add(time.Second)
	b.allow()  // open to half_open (the probe)
	b.dialOK() // half_open to closed
	out := buf.String()
	if got := strings.Count(out, "breaker_state"); got != 3 {
		t.Fatalf("three transitions must log three lines, got %d: %s", got, out)
	}
	for _, pair := range [][2]string{
		{"from", "closed"}, {"to", "open"},
		{"from", "open"}, {"to", "half_open"},
		{"from", "half_open"}, {"to", "closed"},
	} {
		if !strings.Contains(out, `"`+pair[0]+`":"`+pair[1]+`"`) {
			t.Fatalf("the lines must carry the %s %s state: %s", pair[0], pair[1], out)
		}
	}
}
