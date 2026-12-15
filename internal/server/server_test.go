// SPDX-License-Identifier: Apache-2.0
package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

func sampleEnvelope(id string) contract.Envelope {
	return contract.Envelope{
		V:    1,
		Type: "request.get_station",
		ID:   id,
		Ts:   "2027-01-01T00:00:01.500Z",
		Data: json.RawMessage(`{"k":1}`),
	}
}

func TestPipeRoundTrip(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	env := sampleEnvelope("r1")
	go func() {
		_ = WriteFrame(client, env)
	}()
	got, err := ReadFrame(bufio.NewReader(peer))
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := json.Marshal(env)
	b2, _ := json.Marshal(got)
	if string(b1) != string(b2) {
		t.Fatalf("round trip differs:\n%s\n%s", b1, b2)
	}
}

func TestTwoFramesOrderedAndByteEqual(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	first := sampleEnvelope("a")
	second := sampleEnvelope("b")
	go func() {
		_ = WriteFrame(client, first)
		_ = WriteFrame(client, second)
	}()
	// capture the raw wire bytes, then decode them one by one
	raw, err := readAllFrames(peer, 2)
	if err != nil {
		t.Fatal(err)
	}
	var joined []byte
	for _, frame := range raw {
		joined = append(joined, frame...)
		joined = append(joined, '\n')
	}
	r := bufio.NewReader(bytes.NewReader(joined))
	got1, err := ReadFrame(r)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := ReadFrame(r)
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := json.Marshal(got1)
	if !bytes.Equal(b1, raw[0]) {
		t.Fatalf("frame 1 not byte equal:\n%s\n%s", b1, raw[0])
	}
	b2, _ := json.Marshal(got2)
	if !bytes.Equal(b2, raw[1]) {
		t.Fatalf("frame 2 not byte equal:\n%s\n%s", b2, raw[1])
	}
}

// readAllFrames reads n newline terminated frames raw (no decode).
func readAllFrames(r net.Conn, n int) ([][]byte, error) {
	var out [][]byte
	br := bufio.NewReader(r)
	for len(out) < n {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return out, err
		}
		out = append(out, bytes.TrimRight(line, "\n"))
	}
	return out, nil
}

func TestFrameTooLarge(t *testing.T) {
	big := `{"v":1,"type":"request.get_station","id":"x","ts":"2027-01-01T00:00:00Z","data":{"pad":"` +
		strings.Repeat("a", 2*1024*1024) + `"}}`
	r := bufio.NewReader(bytes.NewReader([]byte(big + "\n")))
	_, err := ReadFrame(r)
	if err == nil || !strings.Contains(err.Error(), "frame too large") {
		t.Fatalf("want frame too large, got %v", err)
	}
}

// TestFrameBoundaryExact pins the frame cap arithmetic. The size
// check counts every byte ReadFrame accumulated INCLUDING the
// trailing newline (trimNewline runs after the check), so the
// boundary lands on the buffer length: a line whose bytes plus the
// newline total exactly maxFrame is accepted, the same line plus one
// more pad byte is rejected, and the same maxFrame JSON without the
// newline (EOF terminated) is accepted again. The docs promise
// frames "up to 1 MiB" (the > comparison); the flip to >= is
// mutation M6 and must fail this test.
func TestFrameBoundaryExact(t *testing.T) {
	prefix := `{"v":1,"type":"request.get_station","id":"x","ts":"2027-01-01T00:00:00Z","data":{"pad":"`
	suffix := `"}}`
	// build returns JSON of wireLen-1 bytes: one byte is reserved
	// for the newline the wire adds
	build := func(wireLen int) string {
		return prefix + strings.Repeat("a", wireLen-1-len(prefix)-len(suffix)) + suffix
	}
	// accepted: (maxFrame - 1) JSON bytes + newline = maxFrame total
	exact := bufio.NewReader(bytes.NewReader([]byte(build(maxFrame) + "\n")))
	if _, err := ReadFrame(exact); err != nil {
		t.Fatalf("a frame of exactly maxFrame bytes must be accepted, got %v", err)
	}
	// accepted: maxFrame JSON bytes, EOF terminated (no newline: the
	// buffer ends at the JSON, len(buf) == maxFrame)
	exactEOF := bufio.NewReader(bytes.NewReader([]byte(build(maxFrame + 1))))
	if _, err := ReadFrame(exactEOF); err != nil {
		t.Fatalf("an EOF-terminated frame of exactly maxFrame bytes must be accepted, got %v", err)
	}
	// rejected: maxFrame JSON bytes + newline = maxFrame + 1 total
	over := bufio.NewReader(bytes.NewReader([]byte(build(maxFrame+1) + "\n")))
	if _, err := ReadFrame(over); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("a frame of maxFrame + 1 bytes must be rejected with ErrFrameTooLarge, got %v", err)
	}
}

func TestServeAnswersInternalErrorOnHandlerFailure(t *testing.T) {
	l, err := Serve("127.0.0.1:0", func(c Conn, env contract.Envelope, mem *ConnMemory) (*contract.Envelope, error) {
		return nil, errBoom{}
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := WriteFrame(conn, sampleEnvelope("boom")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := ReadFrame(bufio.NewReader(conn))
	if err != nil {
		t.Fatal(err)
	}
	var rd contract.ResponseData
	if err := json.Unmarshal(got.Data, &rd); err != nil {
		t.Fatal(err)
	}
	if got.ID != "boom" || rd.OK || rd.Error == nil || rd.Error.Code != "internal_error" {
		t.Fatalf("want internal_error response for id boom: %+v", got)
	}
}

type errBoom struct{}

func (errBoom) Error() string { return "boom" }

// TestServeObservedShedsPastMaxConns: the 65th concurrent connection
// is accepted, closed at once with no bytes, and OnShed fires with
// the connection handle.
func TestServeObservedShedsPastMaxConns(t *testing.T) {
	echo := func(c Conn, env contract.Envelope, mem *ConnMemory) (*contract.Envelope, error) {
		resp := env
		return &resp, nil
	}
	shed := make(chan Conn, 1)
	l, err := ServeObserved("127.0.0.1:0", echo, nil, nil, Observer{
		OnShed: func(c Conn) { shed <- c },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	// hold MaxConns connections open, each confirmed by its echo
	holders := make([]net.Conn, MaxConns)
	for i := range holders {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		holders[i] = c
	}
	for i, c := range holders {
		if err := WriteFrame(c, sampleEnvelope("hold"+strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range holders {
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := ReadFrame(bufio.NewReader(c)); err != nil {
			t.Fatalf("the holding connections must be served: %v", err)
		}
	}

	over, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer over.Close()
	_ = over.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, rerr := over.Read(make([]byte, 64))
	if n != 0 {
		t.Fatalf("the shed connection must receive no bytes, got %d", n)
	}
	if rerr == nil {
		t.Fatal("the shed connection must be closed at once")
	}
	select {
	case c := <-shed:
		if c == nil {
			t.Fatal("the shed connection must carry its handle")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OnShed must fire for the connection past the cap")
	}
	for _, c := range holders {
		c.Close()
	}
}

// TestServeObservedReportsFrameTooLarge: an over-length frame ends
// the connection and OnEnd receives ErrFrameTooLarge.
func TestServeObservedReportsFrameTooLarge(t *testing.T) {
	echo := func(c Conn, env contract.Envelope, mem *ConnMemory) (*contract.Envelope, error) {
		resp := env
		return &resp, nil
	}
	ended := make(chan error, 1)
	l, err := ServeObserved("127.0.0.1:0", echo, nil, nil, Observer{
		OnEnd: func(c Conn, err error) { ended <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	big := []byte(`{"v":1,"type":"request.get_station","id":"x","ts":"2027-01-01T00:00:00Z","data":{"pad":"` +
		strings.Repeat("a", 2*1024*1024) + `"}}` + "\n")
	go func() { _, _ = c.Write(big) }()
	select {
	case err := <-ended:
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("OnEnd must report ErrFrameTooLarge, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnEnd must fire when the over-length frame ends the connection")
	}
}

// TestServeStillServesWithoutObserver: Serve delegates to
// ServeObserved with a zero observer and answers as before.
func TestServeStillServesWithoutObserver(t *testing.T) {
	l, err := Serve("127.0.0.1:0", func(c Conn, env contract.Envelope, mem *ConnMemory) (*contract.Envelope, error) {
		resp := env
		return &resp, nil
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := WriteFrame(c, sampleEnvelope("delegate")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := ReadFrame(bufio.NewReader(c))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "delegate" {
		t.Fatalf("Serve must keep answering: %+v", got)
	}
}

func TestLoopbackEphemeralPort(t *testing.T) {
	l, err := Serve("127.0.0.1:0", func(c Conn, env contract.Envelope, mem *ConnMemory) (*contract.Envelope, error) {
		return nil, nil
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 || !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("want a loopback ephemeral port, got %s", l.Addr())
	}
}

func TestConnMemoryEvictsOldest(t *testing.T) {
	mem := NewConnMemory()
	for i := 0; i < 4097; i++ {
		mem.Store("id"+strconv.Itoa(i), sampleEnvelope("id"+strconv.Itoa(i)))
	}
	if _, ok := mem.Lookup("id0"); ok {
		t.Fatal("the oldest entry must be evicted past 4096")
	}
	if _, ok := mem.Lookup("id4096"); !ok {
		t.Fatal("the newest entry must survive")
	}
	mem.Store("new", sampleEnvelope("new"))
	if _, ok := mem.Lookup("id1"); ok {
		t.Fatal("storing one more must evict the next oldest")
	}
}

// TestWriteFrameDropsStalledClient: a write that cannot complete
// within WriteTimeout must fail and close the connection, so a
// client that stopped reading is dropped instead of stalling the
// broadcaster (audit round 3, finding 3).
func TestWriteFrameDropsStalledClient(t *testing.T) {
	orig := WriteTimeout
	WriteTimeout = 50 * time.Millisecond
	t.Cleanup(func() { WriteTimeout = orig })

	a, b := net.Pipe() // b never reads: the write on a cannot complete
	defer a.Close()
	defer b.Close()
	var drops int32
	c := &tcpConn{c: a, onWriteErr: func(Conn, error) { atomic.AddInt32(&drops, 1) }}
	done := make(chan error, 1)
	go func() { done <- c.WriteFrame(contract.Envelope{V: 1, Type: "response", ID: "x"}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the write to a stalled client must fail")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the write did not return: a stalled client stalls the broadcaster")
	}
	if atomic.LoadInt32(&drops) != 1 {
		t.Fatalf("the write error must fire OnWriteErr once, got %d", drops)
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if _, err := b.Read(buf); err == nil {
		t.Fatal("the stalled connection must be closed after the write deadline")
	}
}
