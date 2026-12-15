// SPDX-License-Identifier: Apache-2.0
package control_test

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/control"
)

// newFakeClock returns a wall-clock stub: the pointer advances the
// time the limiter reads.
func newFakeClock() (*time.Time, func() time.Time) {
	t0 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return &t0, func() time.Time { return t0 }
}

// TestLimiterBurstRefillAndRetryAfter: a connection may spend its
// burst at once, waits one token period for more, and refills to the
// burst over time.
func TestLimiterBurstRefillAndRetryAfter(t *testing.T) {
	now, tick := newFakeClock()
	l := control.NewLimiter(2, tick)
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("request %d of the burst must pass", i+1)
		}
	}
	ok, retry := l.Allow("a")
	if ok {
		t.Fatal("the third request must be rejected once the burst is spent")
	}
	if retry < 499*time.Millisecond || retry > 501*time.Millisecond {
		t.Fatalf("one token at rate 2 is half a second, got %v", retry)
	}
	*now = now.Add(500 * time.Millisecond)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("after one token period the request must pass")
	}
	*now = now.Add(2 * time.Second)
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("refilled request %d must pass", i+1)
		}
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("the bucket must bound the burst again")
	}
}

// TestLimiterGlobalBound: the global bucket bounds the whole plane:
// ten connections at burst two spend it, a fresh connection waits
// for the refill.
func TestLimiterGlobalBound(t *testing.T) {
	now, tick := newFakeClock()
	l := control.NewLimiter(2, tick)
	for k := 0; k < 10; k++ {
		key := "conn-" + strconv.Itoa(k)
		for i := 0; i < 2; i++ {
			if ok, _ := l.Allow(key); !ok {
				t.Fatalf("conn %d request %d must pass", k, i+1)
			}
		}
	}
	if ok, _ := l.Allow("conn-fresh"); ok {
		t.Fatal("the global bucket must bound ten connections at burst")
	}
	*now = now.Add(time.Second)
	if ok, _ := l.Allow("conn-fresh"); !ok {
		t.Fatal("after one second the global bucket must refill")
	}
}

// TestLimiterTableCapAndSweep: past 4096 keys the table stops
// allocating buckets, so new keys ride the global bucket alone; once
// the idle sweep frees the table, a new key gets its own bucket back.
func TestLimiterTableCapAndSweep(t *testing.T) {
	now, tick := newFakeClock()
	l := control.NewLimiter(500, tick)
	for k := 0; k < 4096; k++ {
		if ok, _ := l.Allow("k" + strconv.Itoa(k)); !ok {
			t.Fatalf("key %d must pass", k)
		}
	}
	for i := 0; i < 5; i++ {
		if ok, _ := l.Allow("overflow"); !ok {
			t.Fatalf("an overflow key rides the global bucket: request %d", i+1)
		}
	}
	*now = now.Add(61 * time.Second)
	for i := 0; i < 500; i++ {
		if ok, _ := l.Allow("post-sweep"); !ok {
			t.Fatalf("post-sweep request %d must pass", i+1)
		}
	}
	if ok, _ := l.Allow("post-sweep"); ok {
		t.Fatal("a key that swept into the table must get its own bucket (rate 500, request 501)")
	}
}

// TestLimiterRate100Admits100ThenRejects: the default rate admits a
// hundred requests from one connection and rejects the 101st.
func TestLimiterRate100Admits100ThenRejects(t *testing.T) {
	_, tick := newFakeClock()
	l := control.NewLimiter(100, tick)
	for i := 0; i < 100; i++ {
		if ok, _ := l.Allow("conn"); !ok {
			t.Fatalf("request %d of 100 must pass", i+1)
		}
	}
	if ok, _ := l.Allow("conn"); ok {
		t.Fatal("request 101 must be rejected")
	}
}

// TestLimiterDisabledAtRateZero: rate zero admits everything.
func TestLimiterDisabledAtRateZero(t *testing.T) {
	_, tick := newFakeClock()
	l := control.NewLimiter(0, tick)
	for i := 0; i < 10000; i++ {
		if ok, _ := l.Allow("conn"); !ok {
			t.Fatalf("request %d must pass with the limiter off", i+1)
		}
	}
}

// TestRouterRateLimitAnswers429: an over-limit request through
// ServeHTTP answers 429 with a whole-second Retry-After and the
// rate_limited error envelope.
func TestRouterRateLimitAnswers429(t *testing.T) {
	_, tick := newFakeClock()
	r := &control.Router{
		Get:   func(path, rid string) (int, any) { return control.StatusOK, map[string]any{"ok": true} },
		Limit: control.NewLimiter(1, tick),
	}
	req := httptest.NewRequest("GET", "/healthz", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("the first request must pass: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 429 {
		t.Fatalf("the second request must be limited: %d", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After must be whole seconds with a minimum of 1: %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	errObj, _ := body["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "rate_limited" {
		t.Fatalf("the envelope must carry code rate_limited: %v", body)
	}
}
