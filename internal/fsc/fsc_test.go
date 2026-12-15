// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// The controller tests: the option defaults, the transaction buffer
// fed by Observe, and the one connection at a time serving loop.

// newTestController builds the fixture controller over the fixture
// core and a manual clock; the authorise hook records its calls.
func newTestController(t *testing.T) (*Controller, *clock.Clock) {
	t.Helper()
	st, err := core.Load(fscDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(testEpoch, 2027)
	st.AttachClock(clk)
	o := Options{
		Echo: true,
		Authorise: func(fp string, p contract.Preset, u string) error {
			return nil
		},
	}
	return New(st, clk, o), clk
}

// TestNewDefaults: the zero options take the documented defaults:
// the ethernet path, the factory passwords and no echo until wired.
func TestNewDefaults(t *testing.T) {
	st, err := core.Load(fscDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(testEpoch, 2027)
	st.AttachClock(clk)
	c := New(st, clk, Options{})
	if c.o.Path != "ethernet" {
		t.Fatalf("the default path is ethernet, got %q", c.o.Path)
	}
	if c.o.RemotePassword != "hello" || c.o.MainPassword != "hello" {
		t.Fatalf("the factory passwords default the gates, got %q and %q", c.o.RemotePassword, c.o.MainPassword)
	}
	c = New(st, clk, Options{Path: "MODEM"})
	if c.o.Path != "modem" {
		t.Fatalf("the path is case insensitive, got %q", c.o.Path)
	}
	c = New(st, clk, Options{Path: "bogus"})
	if c.o.Path != "ethernet" {
		t.Fatalf("an unknown path falls back to ethernet, got %q", c.o.Path)
	}
}

// txnEnvelope wraps one transaction in an event envelope.
func testTxn(id int64) contract.Transaction {
	return contract.Transaction{TransactionID: id, FuellingPoint: "FP1", Nozzle: "FP1.1",
		VolumeML: 10000, AmountMinor: 100000, UnitPriceMinor: 10000,
		Ts: "2027-01-01T00:00:05.000Z"}
}

func txnEnvelope(id int64) contract.Envelope {
	raw, err := json.Marshal(testTxn(id))
	if err != nil {
		panic(err)
	}
	return contract.Envelope{V: 1, Type: "event.transaction", Data: raw}
}

// TestObserveBuffersTransactionsOnce: the same transaction id lands
// once in the buffer (the event can arrive from the capture hook and
// the frame hook), other ids append in arrival order and non
// transaction envelopes are ignored.
func TestObserveBuffersTransactionsOnce(t *testing.T) {
	c, _ := newTestController(t)
	c.Observe(txnEnvelope(7))
	c.Observe(txnEnvelope(7)) // duplicate id
	c.Observe(txnEnvelope(9))
	c.Observe(contract.Envelope{V: 1, Type: "event.fp_state"})
	c.Observe(contract.Envelope{V: 1, Type: "event.transaction", Data: []byte("{broken")})
	if len(c.order) != 2 || c.order[0] != 7 || c.order[1] != 9 {
		t.Fatalf("the buffer must hold transactions 7 and 9 in order, got %v", c.order)
	}
	if t7 := c.txns[7]; t7.VolumeML != 10000 {
		t.Fatalf("the buffered transaction must carry its payload: %+v", t7)
	}
}

// TestServeOnOneConnectionAtATime: the second connection is served
// only after the first closes.
func TestServeOnOneConnectionAtATime(t *testing.T) {
	c, _ := newTestController(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = c.ServeOn(l)
		close(done)
	}()

	talk := func() {
		t.Helper()
		conn, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 64)
		if _, err := readAtLeast(conn, buf, len("Password: ")); err != nil {
			t.Fatalf("greeting: %v", err)
		}
		if _, err := conn.Write([]byte("hello\n")); err != nil {
			t.Fatal(err)
		}
		if _, err := readAtLeast(conn, buf, len("hello\r\nl>")); err != nil {
			t.Fatalf("login answer: %v (got %q)", err, strings.TrimSpace(string(buf)))
		}
		_ = conn.Close()
	}
	talk()
	talk() // served after the first connection closed

	_ = l.Close()
	<-done
}

// TestServeOnOverlongLineDropsConnection: a line past the length cap
// drops the connection the way the gauge port drops an over-long
// frame; a line inside the cap still answers.
func TestServeOnOverlongLineDropsConnection(t *testing.T) {
	c, _ := newTestController(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = c.ServeOn(l)
		close(done)
	}()

	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	if _, err := readAtLeast(conn, buf, len("Password: ")); err != nil {
		t.Fatalf("greeting: %v", err)
	}

	// a line of 1023 characters (1024 bytes with the newline) is
	// inside the cap and re-prompts like any wrong password
	if _, err := conn.Write([]byte(strings.Repeat("a", 1023) + "\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := readAtLeast(conn, buf, len(strings.Repeat("a", 1023))+
		len("\r\n")+len("Password: ")); err != nil {
		t.Fatalf("the capped but legal line must still answer: %v", err)
	}

	// the 1025 byte line is over the cap and the connection closes
	if _, err := conn.Write([]byte(strings.Repeat("b", 1024) + "\n")); err != nil {
		t.Fatal(err)
	}
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			t.Fatalf("a dropped connection must send nothing more, got %q", buf[:n])
		}
		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			break // the server closed: the cap dropped the connection
		}
		t.Fatalf("the server must close an over-long line's connection, got %v", err)
	}
	_ = conn.Close()

	_ = l.Close()
	<-done
}

// readAtLeast reads until n bytes arrived.
// TestObserverSeesUnknownCommandAndLineTooLong: the observer receives
// unknown_command from the command dispatcher and line_too_long when
// the line cap drops a connection, and Connections tracks the one
// connection the port serves at a time.
func TestObserverSeesUnknownCommandAndLineTooLong(t *testing.T) {
	c, _ := newTestController(t)
	var events []string
	c.SetObserver(func(event string) { events = append(events, event) })

	// an unknown command at the privileged prompt
	s := c.newSession()
	s.Feed("hello")
	s.Feed("HELLO")
	s.Feed("hello")
	if out := string(s.Feed("BOGUS")); out != "BOGUS\r\nUNKNOWN COMMAND\r\nL>" {
		t.Fatalf("an unknown command must answer UNKNOWN COMMAND, got %q", out)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = c.ServeOn(l)
		close(done)
	}()
	if got := c.Connections(); got != 0 {
		t.Fatalf("no connection is served yet, got %d", got)
	}
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	if _, err := readAtLeast(conn, buf, len("Password: ")); err != nil {
		t.Fatalf("greeting: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for c.Connections() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the connection must be served")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := conn.Write([]byte(strings.Repeat("x", 1200) + "\n")); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	for c.Connections() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the dropped connection must release the port")
		}
		time.Sleep(2 * time.Millisecond)
	}
	_ = l.Close()
	<-done

	if len(events) != 2 || events[0] != "unknown_command" || events[1] != "line_too_long" {
		t.Fatalf("the observer must see unknown_command then line_too_long, got %v", events)
	}
}

func readAtLeast(conn net.Conn, buf []byte, n int) (int, error) {
	total := 0
	for total < n {
		read, err := conn.Read(buf[total:])
		total += read
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// TestOverLengthLineWithoutNewlineDrops: a newline-free stream past
// the line cap drops the connection mid-accumulation (SEC-1): the
// running length passing the cap is the drop, newline or not.
func TestOverLengthLineWithoutNewlineDrops(t *testing.T) {
	c, _ := newTestController(t)
	var events []string
	c.SetObserver(func(event string) { events = append(events, event) })

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = c.ServeOn(l)
		close(done)
	}()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	if _, err := readAtLeast(conn, buf, len("Password: ")); err != nil {
		t.Fatalf("greeting: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for c.Connections() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the connection must be served")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := conn.Write([]byte(strings.Repeat("x", 2048))); err != nil {
		t.Fatal(err)
	}
	// the newline never arrives: the cap must end the exchange
	for {
		if _, err := conn.Read(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("the newline-free over-length stream must drop the connection: no close within 5s")
			}
			break
		}
	}
	for c.Connections() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the dropped connection must release the port")
		}
		time.Sleep(2 * time.Millisecond)
	}
	_ = l.Close()
	<-done

	sawDrop := false
	for _, ev := range events {
		if ev == "line_too_long" {
			sawDrop = true
		}
	}
	if !sawDrop {
		t.Fatalf("the observer must see line_too_long, got %v", events)
	}
}

// TestReadIdleTimeoutDefault pins the shipped idle deadline: fifteen
// wall-clock minutes, generous for an interactive operator and a slow
// poller. The mechanism test (the e2e slowloris leg) injects a short
// value; this test fails the day the shipped value drifts.
func TestReadIdleTimeoutDefault(t *testing.T) {
	if ReadIdleTimeout != 15*time.Minute {
		t.Fatalf("ReadIdleTimeout default: want 15m, got %s", ReadIdleTimeout)
	}
}

// TestResetClearsTheBuffer: Reset empties the transaction buffer (the
// station restore rewinds the sequence, so the abandoned timeline's
// transactions must not dedupe the reused numbers).
func TestResetClearsTheBuffer(t *testing.T) {
	c, _ := newTestController(t)
	c.Observe(txnEnvelope(7))
	c.Observe(txnEnvelope(9))
	if got := len(c.buffered()); got != 2 {
		t.Fatalf("two transactions buffered, got %d", got)
	}
	c.Reset()
	if got := len(c.buffered()); got != 0 {
		t.Fatalf("the buffer must be empty after Reset, got %d", got)
	}
	c.Observe(txnEnvelope(7))
	if got := len(c.buffered()); got != 1 {
		t.Fatalf("the reused transaction id must buffer again, got %d", got)
	}
}

// TestZeroStampTransactionMatchesNothingAndRenders: a buffered
// transaction with an unparsable stamp matches no date condition (the
// zero time matches nothing) and the single display form renders the
// zero time conventions instead of failing.
func TestZeroStampTransactionMatchesNothingAndRenders(t *testing.T) {
	s, c, _ := newTestSession(t)
	s.Feed("hello")
	zero := testTxn(7)
	zero.Ts = "not a stamp"
	raw, err := json.Marshal(zero)
	if err != nil {
		t.Fatal(err)
	}
	c.Observe(contract.Envelope{V: 1, Type: "event.transaction", Data: raw})

	if got := showBody(t, s, "SHOW TRANSACTIONS WH DAT=JAN 1,2027"); got != "NO TRANSACTIONS\r\n" {
		t.Fatalf("the zero stamp must match no date condition, got %q", got)
	}
	out := showBody(t, s, "SHOW TRANS 7")
	if !strings.Contains(out, "DATE: JAN 01,0001") || !strings.Contains(out, "TIME: 12:00 AM") {
		t.Fatalf("the zero stamp must render the zero time conventions, got %q", out)
	}
}
