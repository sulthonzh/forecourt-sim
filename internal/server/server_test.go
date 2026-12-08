package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"strconv"
	"strings"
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
