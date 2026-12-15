// SPDX-License-Identifier: Apache-2.0
package recording_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
	"github.com/sulthonzh/forecourt-sim/internal/recording"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// runRecorded boots a station with recording on, runs a scripted
// session (controller request, dispenser request, payment request, a
// printer exchange and control calls), stops it and returns the
// transcript lines.
func runRecorded(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.ndjson")
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0,
		Record: path,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0",
		},
	}
	st, err := app.Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// controller exchange
	fccAddr := st.Addresses()["fcc"]
	conn, err := net.Dial("tcp", fccAddr)
	if err != nil {
		t.Fatal(err)
	}
	req := contract.Envelope{V: 1, Type: "request.get_station", ID: "r1", Ts: "2027-01-01T00:00:01.000Z", Data: json.RawMessage(`{}`)}
	if err := server.WriteFrame(conn, req); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := server.ReadFrame(r); err != nil {
		t.Fatal(err)
	}

	// dispenser exchange
	dconn, err := net.Dial("tcp", st.Addresses()["dispenser"])
	if err != nil {
		t.Fatal(err)
	}
	dreq := contract.Envelope{V: 1, Type: "request.get_status", ID: "d1", Ts: "2027-01-01T00:00:02.000Z", Data: json.RawMessage(`{"dispenser":"FP1"}`)}
	if err := server.WriteFrame(dconn, dreq); err != nil {
		t.Fatal(err)
	}
	_ = dconn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := server.ReadFrame(bufio.NewReader(dconn)); err != nil {
		t.Fatal(err)
	}

	// payment exchange
	pconn, err := net.Dial("tcp", st.Addresses()["payment"])
	if err != nil {
		t.Fatal(err)
	}
	preq := contract.Envelope{V: 1, Type: "request.sale", ID: "p1", Ts: "2027-01-01T00:00:03.000Z",
		Data: json.RawMessage(`{"reference":"pay-1","amount_minor":100000,"currency":"IDR","method":"card"}`)}
	if err := server.WriteFrame(pconn, preq); err != nil {
		t.Fatal(err)
	}
	_ = pconn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := server.ReadFrame(bufio.NewReader(pconn)); err != nil {
		t.Fatal(err)
	}

	// printer exchange: init, one line, cut
	pbytes := append([]byte{0x1B, 0x40}, append([]byte("FORECOURT SIM\n"), 0x1D, 0x56, 0x00)...)
	pc, err := net.Dial("tcp", st.Addresses()["printer"])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Write(pbytes); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	pc.Close()

	// control calls
	router := st.ControlRouter()
	router.Get("/healthz", "")
	ms := int64(1000)
	router.Post("/clock", mustJSON(t, contract.ClockInput{AdvanceMS: &ms}), "")

	conn.Close()
	dconn.Close()
	pconn.Close()
	time.Sleep(100 * time.Millisecond)

	// stop the station: the end record is written at shutdown
	cancel()
	<-done

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decodeLines(t *testing.T, lines []string) []contract.TranscriptRecord {
	t.Helper()
	var out []contract.TranscriptRecord
	for _, line := range lines {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func TestTranscriptShapeAndReplay(t *testing.T) {
	lines := runRecorded(t)
	recs := decodeLines(t, lines)
	if recs[0].Kind != "header" {
		t.Fatalf("first record must be the header, got %s", recs[0].Kind)
	}
	if recs[0].Seed == nil || *recs[0].Seed != 2027 || recs[0].Config == nil {
		t.Fatalf("header carries seed and config: %+v", recs[0])
	}
	if recs[len(recs)-1].Kind != "end" {
		t.Fatalf("last record must be end, got %s", recs[len(recs)-1].Kind)
	}
	// every request has a matching response record
	requests := map[string]bool{}
	responses := map[string]bool{}
	for _, rec := range recs {
		switch rec.Kind {
		case "fcc_in", "disp_in", "pay_in":
			var env contract.Envelope
			if err := json.Unmarshal(rec.Msg, &env); err != nil {
				t.Fatal(err)
			}
			requests[env.ID] = true
		case "fcc_out", "disp_out", "pay_out":
			var env contract.Envelope
			if err := json.Unmarshal(rec.Msg, &env); err != nil {
				t.Fatal(err)
			}
			if env.Type == "response" {
				responses[env.ID] = true
			}
		}
	}
	for id := range requests {
		if !responses[id] {
			t.Fatalf("request %s has no response record", id)
		}
	}
	// a printer exchange is in the transcript
	printerIn, printerOut := false, false
	for _, rec := range recs {
		switch rec.Kind {
		case "printer_in":
			raw, err := base64.StdEncoding.DecodeString(rec.Raw)
			if err != nil || len(raw) == 0 {
				t.Fatalf("printer_in carries base64 raw: %v", err)
			}
			printerIn = true
		case "printer_out":
			printerOut = true
		}
	}
	if !printerIn || !printerOut {
		t.Fatalf("printer exchange missing: in %t out %t", printerIn, printerOut)
	}

	// replay: 0 mismatched
	rep, err := recording.ReplayFile(pathOf(t, lines))
	if err != nil && rep.Outputs == 0 {
		t.Fatal(err)
	}
	if rep.Mismatched != 0 {
		t.Fatalf("replay must match: %+v", rep)
	}
}

func pathOf(t *testing.T, lines []string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "t.ndjson")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestShuffledLinesStillReplay(t *testing.T) {
	lines := runRecorded(t)
	if len(lines) < 5 {
		t.Fatalf("transcript too short: %d", len(lines))
	}
	// shuffle everything except the first (header) and last (end)
	mid := lines[1 : len(lines)-1]
	for i := len(mid) - 1; i > 0; i-- {
		j := (i * 7) % (i + 1)
		mid[i], mid[j] = mid[j], mid[i]
	}
	shuffled := append([]string{lines[0]}, append(mid, lines[len(lines)-1])...)
	path := pathOf(t, shuffled)
	rep, err := recording.ReplayFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Mismatched != 0 {
		t.Fatalf("shuffled replay must still match (replay sorts by ts then seq): %+v", rep)
	}
}

func TestFlippedByteReportsExactlyOneMismatch(t *testing.T) {
	lines := runRecorded(t)
	// flip one byte inside a recorded fcc_out response line
	for i, line := range lines {
		if strings.Contains(line, `"type":"response"`) && strings.Contains(line, `"id":"r1"`) {
			lines[i] = strings.Replace(line, `"ok":true`, `"ok":false`, 1)
			break
		}
	}
	path := pathOf(t, lines)
	rep, err := recording.ReplayFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Mismatched != 1 {
		t.Fatalf("flipping one recorded output byte must report exactly 1 mismatch, got %+v", rep)
	}
}

func TestProxyRecordsBothDirections(t *testing.T) {
	// an echo target
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					frame, err := server.ReadFrame(r)
					if err != nil {
						return
					}
					if err := server.WriteFrame(c, frame); err != nil {
						return
					}
				}
			}()
		}
	}()

	// pre-bind a port to know it, drop it, and start the proxy on it
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	known := l.Addr().String()
	l.Close()

	dir := t.TempDir()
	out := filepath.Join(dir, "proxy.ndjson")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, perr := recording.Proxy(ctx, recording.ProxyConfig{
			Listen: known, Target: up.Addr().String(), Out: out, Endpoint: "fcc",
		})
		done <- perr
	}()
	time.Sleep(100 * time.Millisecond)
	c, err := net.Dial("tcp", known)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	env := contract.Envelope{V: 1, Type: "request.get_station", ID: "e1", Ts: "2027-01-01T00:00:00.000Z", Data: json.RawMessage(`{}`)}
	if err := server.WriteFrame(c, env); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := server.ReadFrame(bufio.NewReader(c))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "e1" {
		t.Fatalf("echo: %+v", got)
	}
	c.Close()
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var ins, outs int
	for _, line := range lines {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		switch rec.Kind {
		case "fcc_in":
			ins++
		case "fcc_out":
			outs++
		}
	}
	if ins < 1 || outs < 1 {
		t.Fatalf("the proxy must record both directions: %d in, %d out (%s)", ins, outs, lines)
	}
}

// TestMetricsScrapeLeavesTranscriptByteIdentical: a /metrics scrape
// during a recorded run writes no transcript record and consumes no
// station sequence number: the transcript with a scrape is
// byte-identical to the one without.
func TestMetricsScrapeLeavesTranscriptByteIdentical(t *testing.T) {
	run := func(scrape bool) string {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "transcript.ndjson")
		opts := app.Options{
			ClockMode: "manual", Seed: 2027, Speed: 1.0, Record: path,
			Listen: app.Listen{
				FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
				Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
				Control: "127.0.0.1:0",
			},
		}
		st, err := app.Load("", opts)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			_, _ = st.Serve(ctx)
			close(done)
		}()
		deadline := time.Now().Add(3 * time.Second)
		for len(st.Addresses()) < 5 {
			if time.Now().After(deadline) {
				t.Fatal("listeners did not start")
			}
			time.Sleep(5 * time.Millisecond)
		}

		// one controller exchange over the wire
		conn, err := net.Dial("tcp", st.Addresses()["fcc"])
		if err != nil {
			t.Fatal(err)
		}
		req := contract.Envelope{V: 1, Type: "request.get_station", ID: "r1", Ts: "2027-01-01T00:00:01.000Z", Data: json.RawMessage(`{}`)}
		if err := server.WriteFrame(conn, req); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(conn)
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := server.ReadFrame(r); err != nil {
			t.Fatal(err)
		}

		// identical control calls through the real HTTP listener; the
		// scrape sits between them in the scraped run
		call := func(p string) string {
			resp, err := http.Get("http://" + st.Addresses()["control"] + p)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		call("/healthz")
		if scrape {
			body := call("/metrics")
			if !strings.Contains(body, "# TYPE forecourt_sim_messages_total counter") {
				t.Fatalf("the scrape must answer the metrics text:\n%s", body)
			}
		}
		call("/station")

		conn.Close()
		time.Sleep(100 * time.Millisecond)
		cancel()
		<-done

		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	without := run(false)
	with := run(true)
	if without != with {
		t.Fatalf("a /metrics scrape must leave the transcript byte-identical:\nwithout:\n%s\nwith:\n%s", without, with)
	}
	if !strings.Contains(without, `"ctl_res"`) {
		t.Fatalf("the transcript must carry the control calls:\n%s", without)
	}
}

// TestRateLimitedRejectionStaysOutOfTranscript: a 429 answered
// through the real control listener with recording on writes no
// transcript record: the rejection returns before the recording
// wrappers, while the admitted requests record their pairs.
func TestRateLimitedRejectionStaysOutOfTranscript(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.ndjson")
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, Record: path,
		ControlRateLimit: 1,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0",
		},
	}
	st, err := app.Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// hammer past the burst: the client reuses its keep-alive
	// connection, so the per-connection bucket runs dry and the
	// plane answers 429 with the rate_limited code
	client := &http.Client{}
	var rejected bool
	for i := 0; i < 12; i++ {
		resp, err := client.Get("http://" + st.Addresses()["control"] + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			rejected = true
			if !strings.Contains(string(b), "rate_limited") {
				t.Fatalf("the 429 body must carry the rate_limited code: %s", b)
			}
		}
	}
	if !rejected {
		t.Fatal("the hammering must meet at least one 429")
	}
	cancel()
	<-done

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"ctl_req"`) {
		t.Fatalf("the admitted requests must record their pairs:\n%s", raw)
	}
	if strings.Contains(string(raw), "rate_limited") || strings.Contains(string(raw), `"status":429`) {
		t.Fatalf("the rejection must never reach the transcript:\n%s", raw)
	}
}

// logCapture hands every operation log line to a channel.
type logCapture struct{ ch chan string }

func (l *logCapture) Write(b []byte) (int, error) {
	select {
	case l.ch <- strings.TrimRight(string(b), "\n"):
	default:
	}
	return len(b), nil
}

func (l *logCapture) drain() string {
	var lines []string
	for {
		select {
		case line := <-l.ch:
			lines = append(lines, line)
		default:
			return strings.Join(lines, "\n")
		}
	}
}

// waitProxy waits until the proxy's listener accepts.
func waitProxy(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the proxy did not start: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// dialShed connects and asserts the connection is closed at once
// with no bytes.
func dialShed(t *testing.T, addr string) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, rerr := c.Read(make([]byte, 64))
	if n != 0 {
		t.Fatalf("the shed connection must receive no bytes, got %d", n)
	}
	if rerr == nil {
		t.Fatal("the shed connection must be closed at once")
	}
}

// reservePort binds an ephemeral port, notes its address and drops
// it, so the test can start its own listener on the same address.
func reservePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

// TestProxySurvivesDeadTargetAndRecovers: a dead target sheds its
// client connections (the failed dial opens the breaker, which sheds
// the next connection at once), the proxy keeps running, recovers
// once a target returns after the cooldown, and still writes the end
// record.
func TestProxySurvivesDeadTargetAndRecovers(t *testing.T) {
	target := reservePort(t)
	proxy := reservePort(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "proxy.ndjson")
	capture := &logCapture{ch: make(chan string, 64)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, perr := recording.Proxy(ctx, recording.ProxyConfig{
			Listen: proxy, Target: target, Out: out, Endpoint: "fcc",
			BreakerThreshold: 1, BreakerCooldown: 100 * time.Millisecond,
			Log: oplog.New(capture),
		})
		done <- perr
	}()
	waitProxy(t, proxy) // this connection dials the dead target and is shed
	time.Sleep(20 * time.Millisecond)
	dialShed(t, proxy) // the breaker is open: shed without dialing

	// after the cooldown the probe goes through once a target listens
	time.Sleep(120 * time.Millisecond)
	up, err := net.Listen("tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					frame, err := server.ReadFrame(r)
					if err != nil {
						return
					}
					if err := server.WriteFrame(c, frame); err != nil {
						return
					}
				}
			}()
		}
	}()
	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	env := contract.Envelope{V: 1, Type: "request.get_station", ID: "e1", Ts: "2027-01-01T00:00:00.000Z", Data: json.RawMessage(`{}`)}
	if err := server.WriteFrame(c, env); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := server.ReadFrame(bufio.NewReader(c))
	if err != nil {
		t.Fatalf("the recovered proxy must answer: %v", err)
	}
	if got.ID != "e1" {
		t.Fatalf("echo: %+v", got)
	}
	c.Close()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var last contract.TranscriptRecord
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if last.Kind != "end" {
		t.Fatalf("the transcript must end with the end record, got %s", last.Kind)
	}
	logs := capture.drain()
	for _, want := range []string{"proxy_listening", "proxy_dial_failed", "proxy_shed", "proxy_stopped"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("the operation log must carry %s:\n%s", want, logs)
		}
	}
}

// TestProxyIdleTimeoutEndsSilentUpstream: a target that accepts but
// never writes ends the exchange at the idle deadline: both
// connections close and the client does not hang.
func TestProxyIdleTimeoutEndsSilentUpstream(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() {
				buf := make([]byte, 1024)
				for {
					if _, err := c.Read(buf); err != nil {
						c.Close()
						return
					}
				}
			}()
		}
	}()
	proxy := reservePort(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "proxy.ndjson")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, perr := recording.Proxy(ctx, recording.ProxyConfig{
			Listen: proxy, Target: up.Addr().String(), Out: out, Endpoint: "fcc",
			IdleTimeout: 150 * time.Millisecond, BreakerThreshold: 5,
		})
		done <- perr
	}()
	waitProxy(t, proxy)

	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	env := contract.Envelope{V: 1, Type: "request.get_station", ID: "e1", Ts: "2027-01-01T00:00:00.000Z", Data: json.RawMessage(`{}`)}
	if err := server.WriteFrame(c, env); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	start := time.Now()
	buf := make([]byte, 64)
	_, rerr := c.Read(buf)
	if rerr == nil {
		t.Fatal("the silent upstream must end the exchange")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the idle deadline must end the exchange, took %v", elapsed)
	}
	cancel()
	<-done
}

// TestProxySequentialIdleTimeoutsOpenBreaker: five sequential
// silent-upstream connections open the breaker. Each one dials
// fine, so a dial must not end the failure run (otherwise the count
// alternates 1-0-1-0 and only concurrent silences ever open it);
// the run ends on a connection's first received upstream frame,
// the fifth sequential timeout opens, and the sixth connection is
// shed at once.
func TestProxySequentialIdleTimeoutsOpenBreaker(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() {
				buf := make([]byte, 1024)
				for {
					if _, err := c.Read(buf); err != nil {
						c.Close()
						return
					}
				}
			}()
		}
	}()
	proxy := reservePort(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "proxy.ndjson")
	capture := &logCapture{ch: make(chan string, 64)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, perr := recording.Proxy(ctx, recording.ProxyConfig{
			Listen: proxy, Target: up.Addr().String(), Out: out, Endpoint: "fcc",
			IdleTimeout: 150 * time.Millisecond, BreakerThreshold: 5,
			BreakerCooldown: 30 * time.Second, Log: oplog.New(capture),
		})
		done <- perr
	}()
	waitProxy(t, proxy)

	for i := 0; i < 5; i++ {
		c, err := net.Dial("tcp", proxy)
		if err != nil {
			t.Fatal(err)
		}
		env := contract.Envelope{V: 1, Type: "request.get_station", ID: "e1", Ts: "2027-01-01T00:00:00.000Z", Data: json.RawMessage(`{}`)}
		if err := server.WriteFrame(c, env); err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, rerr := c.Read(make([]byte, 64)); rerr == nil {
			t.Fatalf("connection %d: the silent upstream must end the exchange", i+1)
		}
		c.Close()
	}
	waitLog(t, capture, `"to":"open"`)
	dialShed(t, proxy)
	cancel()
	<-done
}

// waitLog polls the captured operation log lines until want appears.
func waitLog(t *testing.T, c *logCapture, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if strings.Contains(c.drain(), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the operation log must carry %s:\n%s", want, c.drain())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestProxyDialDeadlineFiresAgainstBlackhole: a target whose
// handshake never completes (a socket with a backlog of one and one
// parked connection) ends the dial at its deadline; the client
// connection is closed instead of hanging.
func TestProxyDialDeadlineFiresAgainstBlackhole(t *testing.T) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 1); err != nil {
		t.Fatal(err)
	}
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	target := fmt.Sprintf("127.0.0.1:%d", sa.(*syscall.SockaddrInet4).Port)
	// park one connection so the accept queue stays full: the next
	// handshake never completes
	parked, err := net.Dial("tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	defer parked.Close()

	proxy := reservePort(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "proxy.ndjson")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, perr := recording.Proxy(ctx, recording.ProxyConfig{
			Listen: proxy, Target: target, Out: out, Endpoint: "fcc",
			DialTimeout: 250 * time.Millisecond, BreakerThreshold: 5,
		})
		done <- perr
	}()
	waitProxy(t, proxy)

	start := time.Now()
	dialShed(t, proxy)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the dial deadline must fire, took %v", elapsed)
	}
	cancel()
	<-done
}

// TestReplayRejectsCorruptLine pins the documented refusal: a
// transcript line that is not JSON is an error, not a skip (audit
// round 3, finding 2: the error path had no test).
func TestReplayRejectsCorruptLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "corrupt.ndjson")
	lines := "{\"kind\":\"header\",\"seed\":2027}\nnot json at all\n"
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := recording.ReplayFile(path)
	if err == nil || !strings.Contains(err.Error(), "transcript line") {
		t.Fatalf("want a transcript line error, got %v", err)
	}
}

// TestTwentyConnectionTranscriptReplaysClean is the wave's
// acceptance capstone: twenty controller connections on one
// in-process station, a scripted round-based exchange, record,
// replay, zero mismatches. It pins the canonical recorder
// multiplicity at broadcast scale: one fcc_out record per emitted
// output (40 responses + 20 events = 60), independent of connection
// count. The soak's 20-connection transcript failed exactly here
// (137551 false mismatches) while the recorder was still writing one
// record per receiving connection.
func TestTwentyConnectionTranscriptReplaysClean(t *testing.T) {
	const conns = 20
	const wantIn = 2 * conns  // one get_station + one set_price per connection
	const wantOut = 3 * conns // 2 responses + 1 broadcast event per set_price round
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.ndjson")
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0,
		Record: path,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0",
		},
	}
	st, err := app.Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cs := make([]net.Conn, conns)
	rs := make([]*bufio.Reader, conns)
	for i := range cs {
		c, err := net.Dial("tcp", st.Addresses()["fcc"])
		if err != nil {
			t.Fatal(err)
		}
		cs[i] = c
		rs[i] = bufio.NewReader(c)
	}
	refresh := func() {
		for _, c := range cs {
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		}
	}

	// The exchange is strictly round-based: a round ends only when
	// every connection has read every frame the round produces.
	// Records and seq stamps land before the socket writes that
	// deliver them, so the last read of a round proves the whole
	// round is recorded; the next round's stamps cannot interleave.

	// round 1: one get_station per connection (response only)
	for i := range cs {
		req := contract.Envelope{V: 1, Type: "request.get_station",
			ID:   fmt.Sprintf("gs-%d", i),
			Ts:   "2027-01-01T00:00:01.000Z",
			Data: json.RawMessage(`{}`)}
		if err := server.WriteFrame(cs[i], req); err != nil {
			t.Fatal(err)
		}
		refresh()
		if _, err := server.ReadFrame(rs[i]); err != nil {
			t.Fatal(err)
		}
	}

	// round 2: one set_price per connection: its own response plus
	// event.price_changed broadcast to all twenty
	for i := range cs {
		req := contract.Envelope{V: 1, Type: "request.set_price",
			ID:   fmt.Sprintf("sp-%d", i),
			Ts:   "2027-01-01T00:00:02.000Z",
			Data: json.RawMessage(fmt.Sprintf(`{"product_id":"GAS95","unit_price_minor":%d}`, 10000+i))}
		if err := server.WriteFrame(cs[i], req); err != nil {
			t.Fatal(err)
		}
		refresh()
		// the asking connection reads its response first (writeTo
		// precedes the fan-out)
		if _, err := server.ReadFrame(rs[i]); err != nil {
			t.Fatal(err)
		}
		// every connection reads the broadcast event: when the last
		// one lands, the round is fully processed and recorded
		for j := range cs {
			if _, err := server.ReadFrame(rs[j]); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, c := range cs {
		_ = c.Close()
	}
	cancel()
	<-done

	rep, err := recording.ReplayFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Inputs != wantIn {
		t.Fatalf("want %d inputs, got %+v", wantIn, rep)
	}
	if rep.Outputs != wantOut {
		t.Fatalf("one fcc_out per emission: want %d outputs, got %+v", wantOut, rep)
	}
	if rep.Mismatched != 0 {
		t.Fatalf("multi-connection replay must match, got %+v", rep)
	}
	if rep.Matched != rep.Outputs {
		t.Fatalf("every output must match, got %+v", rep)
	}
}
