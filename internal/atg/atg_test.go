// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bufio"
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// stationDoc mirrors the embedded default station: three products,
// three tanks, four fuelling points.
func stationDoc() contract.StationDocument {
	return contract.StationDocument{
		StationID: "stn-01",
		Name:      "Forecourt Sim Station One",
		Currency:  "IDR",
		Products: []contract.Product{
			{ID: "GAS95", Name: "Gasoline 95", UnitPriceMinor: 10000},
			{ID: "GAS98", Name: "Gasoline 98", UnitPriceMinor: 12500},
			{ID: "DSL", Name: "Diesel", UnitPriceMinor: 6800},
		},
		Tanks: []contract.Tank{
			{ID: "T1", ProductID: "GAS95", CapacityML: 30000000, OpeningStockML: 20000000},
			{ID: "T2", ProductID: "GAS98", CapacityML: 25000000, OpeningStockML: 15000000},
			{ID: "T3", ProductID: "DSL", CapacityML: 20000000, OpeningStockML: 10000000},
		},
		FuellingPoints: []contract.FuellingPoint{
			{ID: "FP1", Label: "1", Nozzles: []contract.Nozzle{{ID: "FP1.1", ProductID: "GAS95"}}},
			{ID: "FP2", Label: "2", Nozzles: []contract.Nozzle{{ID: "FP2.1", ProductID: "GAS95"}}},
			{ID: "FP3", Label: "3", Nozzles: []contract.Nozzle{{ID: "FP3.1", ProductID: "GAS98"}}},
			{ID: "FP4", Label: "4", Nozzles: []contract.Nozzle{{ID: "FP4.1", ProductID: "DSL"}}},
		},
	}
}

func newGauge(t *testing.T) *Gauge {
	t.Helper()
	st, err := core.Load(stationDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 2027)
	return New(st, clk, "tls2")
}

// startGauge serves a gauge on an ephemeral loopback port and returns
// the address plus a stop function.
func startGauge(t *testing.T, g *Gauge) (string, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = g.ServeOn(l)
		close(done)
	}()
	return l.Addr().String(), func() {
		_ = l.Close()
		<-done
	}
}

func dialGauge(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

// exchange sends one request frame and reads one response frame.
func exchange(t *testing.T, c net.Conn, request string) []byte {
	t.Helper()
	if _, err := c.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	resp, err := bufio.NewReader(c).ReadBytes(ETX)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp
}

// checksumSum adds the message bytes and the encoded checksum the way
// a host verifies the wire: everything must add to zero mod 65536.
func checksumSum(t *testing.T, resp []byte) int {
	t.Helper()
	body := resp[:len(resp)-1] // without ETX
	sum := 0
	for _, b := range body[:len(body)-4] {
		sum += int(b)
	}
	sum += checksumValue(t, string(body[len(body)-4:]))
	return sum
}

func TestServeRespondsOnTCP(t *testing.T) {
	g := newGauge(t)
	addr, stop := startGauge(t, g)
	defer stop()
	c := dialGauge(t, addr)
	defer func() { _ = c.Close() }()

	resp := exchange(t, c, "\x01i10100\x03")
	if resp[0] != SOH || resp[len(resp)-1] != ETX {
		t.Fatalf("response must open with SOH and close with ETX: %q", resp)
	}
	if !bytes.HasPrefix(resp, []byte{SOH, 'i', '1', '0', '1', '0', '0'}) {
		t.Fatalf("the function code must be echoed: %q", resp)
	}
	if sum := checksumSum(t, resp); sum%65536 != 0 {
		t.Fatalf("the response checksum must verify, got %d", sum)
	}
}

func TestServeServesOneConnectionAtATime(t *testing.T) {
	g := newGauge(t)
	addr, stop := startGauge(t, g)
	defer stop()
	c1 := dialGauge(t, addr)
	resp := exchange(t, c1, "\x01i10100\x03")
	if len(resp) == 0 {
		t.Fatal("the first connection must be answered")
	}

	// A second connection completes its TCP handshake but is not
	// served while the first stays open: the console serves one host.
	c2 := dialGauge(t, addr)
	defer func() { _ = c2.Close() }()
	if _, err := c2.Write([]byte("\x01i10100\x03")); err != nil {
		t.Fatal(err)
	}
	_ = c2.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := bufio.NewReader(c2).ReadByte(); err == nil {
		t.Fatal("the second connection must wait while the first is served")
	}
	_ = c2.SetReadDeadline(time.Time{})

	// With the first connection closed the queued request is answered.
	_ = c1.Close()
	_ = c2.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp2, err := bufio.NewReader(c2).ReadBytes(ETX)
	if err != nil || len(resp2) == 0 {
		t.Fatalf("the queued request must be answered after the first connection closes: %v", err)
	}
}

func TestServeEscapeDiscardsPartialInput(t *testing.T) {
	g := newGauge(t)
	addr, stop := startGauge(t, g)
	defer stop()
	c := dialGauge(t, addr)
	defer func() { _ = c.Close() }()

	// Garbage without ETX, an escape, then a well formed request: the
	// escape halts the half formed exchange and only the good frame
	// gets one response.
	if _, err := c.Write([]byte("junk\x01I99999\x1b")); err != nil {
		t.Fatal(err)
	}
	resp := exchange(t, c, "\x01i10100\x03")
	if !bytes.Contains(resp, []byte("i10100")) {
		t.Fatalf("only the well formed frame must be answered: %q", resp)
	}
	_ = c.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if extra, err := bufio.NewReader(c).ReadBytes(ETX); err == nil {
		t.Fatalf("no second response may arrive, got %q", extra)
	}
}

func TestHandleMalformedStaysSilent(t *testing.T) {
	g := newGauge(t)
	cases := map[string][]byte{
		"no control characters": []byte("I20100"),
		"runt":                  {SOH, 'I', '2', ETX},
		"no ETX":                {SOH, 'I', '2', '0', '1', '0', '0'},
		"non printable":         {SOH, 0x02, '2', '0', '1', '0', '0', ETX},
		"escape inside":         {SOH, 'I', '2', 0x1b, '0', '0', ETX},
	}
	for name, req := range cases {
		if got := g.Handle(req); got != nil {
			t.Fatalf("%s: a malformed request must be answered with silence, got %q", name, got)
		}
	}
}

func TestHandleUnknownFunctionAnswers9999(t *testing.T) {
	g := newGauge(t)
	got := g.Handle([]byte{SOH, 'I', '9', '9', '9', '9', '9', ETX})
	want := []byte{SOH, '9', '9', '9', '9', 'F', 'F', '1', 'B', ETX}
	if !bytes.Equal(got, want) {
		t.Fatalf("want %q, got %q", want, got)
	}
}

func TestNewNormalizesProfile(t *testing.T) {
	st, err := core.Load(stationDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 2027)
	for _, p := range []string{"tls2", "tls-250", "franklin"} {
		g := New(st, clk, p)
		if g.Profile() != p {
			t.Fatalf("profile %q must be kept, got %q", p, g.Profile())
		}
	}
	if got := New(st, clk, "unknown").Profile(); got != "tls2" {
		t.Fatalf("an unknown profile must fall back to tls2, got %q", got)
	}
}

// TestObserverSeesUnknownCodeAndBufferOverflow: the observer receives
// unknown_code for every fixed 9999 answer (the dispatch fallback, the
// data guard, the HLD unrecognized request) and buffer_overflow when
// the receive buffer overflows without ETX; Connections tracks the one
// connection the console serves at a time.
func TestObserverSeesUnknownCodeAndBufferOverflow(t *testing.T) {
	g := newGauge(t)
	var events []string
	g.SetObserver(func(event string) { events = append(events, event) })

	// the dispatch fallback answers the fixed error frame
	if got := g.Handle([]byte{SOH, 'I', '9', '9', '9', '9', '9', ETX}); got == nil {
		t.Fatal("an unknown function code must answer the fixed error frame")
	}
	// a frame that carries data on a non-HLD profile is not an
	// implemented inquire
	if got := g.Handle([]byte{SOH, 'I', '1', '0', '1', '0', '0', 'X', ETX}); got == nil {
		t.Fatal("a data-carrying frame must answer the fixed error frame")
	}
	// the tls-hld profile: an unrecognized request answers the bare
	// 9999 frame
	st, err := core.Load(stationDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	hld := New(st, clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 2027), ProfileTLSHLD)
	hld.SetObserver(func(event string) { events = append(events, event) })
	if got := hld.Handle([]byte{SOH, 'I', '2', '9', '9', '0', '0', ETX}); got == nil {
		t.Fatal("an unrecognized HLD request must answer the bare error frame")
	}

	// the receive buffer: a flood without ETX overflows and drops the
	// connection
	addr, stop := startGauge(t, g)
	defer stop()
	if got := g.Connections(); got != 0 {
		t.Fatalf("no connection is served yet, got %d", got)
	}
	conn := dialGauge(t, addr)
	deadline := time.Now().Add(3 * time.Second)
	for g.Connections() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the connection must be served")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := conn.Write(bytes.Repeat([]byte{'x'}, 1100)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	for {
		if _, err := conn.Read(buf); err != nil {
			break
		}
	}
	for g.Connections() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the dropped connection must release the port")
		}
		time.Sleep(2 * time.Millisecond)
	}

	if len(events) != 4 || events[0] != "unknown_code" || events[1] != "unknown_code" ||
		events[2] != "unknown_code" || events[3] != "buffer_overflow" {
		t.Fatalf("the observer must see three unknown_code then buffer_overflow, got %v", events)
	}
}

// TestReadIdleTimeoutDefault pins the shipped idle deadline: fifteen
// wall-clock minutes, generous for a slow console poller. The
// mechanism test (the e2e slowloris leg) injects a short value; this
// test fails the day the shipped value drifts.
func TestReadIdleTimeoutDefault(t *testing.T) {
	if ReadIdleTimeout != 15*time.Minute {
		t.Fatalf("ReadIdleTimeout default: want 15m, got %s", ReadIdleTimeout)
	}
}
