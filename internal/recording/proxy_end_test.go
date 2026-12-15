// SPDX-License-Identifier: Apache-2.0
package recording_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/recording"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestProxyConcurrentFramesAreLockSafe: one connection drives both
// pumps at once (the client sends while the upstream answers), so
// both directions record into the shared transcript writer
// concurrently. The writer must be lock guarded: the race detector
// is the assertion, and a torn or interleaved line would fail the
// parse check even without it.
func TestProxyConcurrentFramesAreLockSafe(t *testing.T) {
	// an echo target
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, aerr := up.Accept()
			if aerr != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					frame, rerr := server.ReadFrame(r)
					if rerr != nil {
						return
					}
					if werr := server.WriteFrame(c, frame); werr != nil {
						return
					}
				}
			}()
		}
	}()

	// pre-bind a port to know it, drop it, start the proxy on it
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	known := l.Addr().String()
	l.Close()

	out := filepath.Join(t.TempDir(), "proxy.ndjson")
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
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		cancel()
		t.Fatal(err)
	}

	// drain the echoes while blasting frames: both pumps record at
	// once, which is the concurrent case the writer must survive
	stop := make(chan struct{})
	go func() {
		r := bufio.NewReader(c)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, rerr := server.ReadFrame(r); rerr != nil {
				return
			}
		}
	}()
	env := contract.Envelope{V: 1, Type: "request.get_station", Ts: "2027-01-01T00:00:00.000Z", Data: json.RawMessage(`{}`)}
	for i := 0; i < 100; i++ {
		env.ID = fmt.Sprintf("e%d", i)
		if err := server.WriteFrame(c, env); err != nil {
			cancel()
			t.Fatal(err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Proxy did not return on cancel")
	}

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 201 {
		t.Fatalf("want at least 201 lines (header, 200 frames, end), got %d", len(lines))
	}
	for _, line := range lines {
		var rec contract.TranscriptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("a torn or interleaved line survived the concurrent recording: %q", line)
		}
	}
	var rec contract.TranscriptRecord
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Kind != "end" {
		t.Fatalf("the end record must stay last, got %q", rec.Kind)
	}
}

// TestProxyEndRecordStaysLast: a clean stop must leave the end
// record last (replay refuses anything after it, the same refusal
// as a kill -9 file). The straggler here is the upstream answering
// after the recorder stopped: the pump that copies upstream frames
// must not record that answer past the end.
func TestProxyEndRecordStaysLast(t *testing.T) {
	// a stub upstream that accepts one connection and stays quiet
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	upConnCh := make(chan net.Conn, 1)
	go func() {
		c, aerr := up.Accept()
		if aerr != nil {
			return
		}
		upConnCh <- c
		go io.Copy(io.Discard, c)
	}()

	// pre-bind a port to know it, drop it, start the proxy on it
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	known := l.Addr().String()
	l.Close()

	out := filepath.Join(t.TempDir(), "proxy.ndjson")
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
		cancel()
		t.Fatal(err)
	}
	var upConn net.Conn
	select {
	case upConn = <-upConnCh:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("the upstream connection never arrived")
	}

	// the stop: the end record lands and the run returns
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Proxy did not return on cancel")
	}

	// the straggler: the upstream answers after the end record
	straggler := contract.Envelope{V: 1, Type: "response", ID: "e1", Ts: "2027-01-01T00:00:00.100Z", Data: json.RawMessage(`{"ok":true}`)}
	_ = server.WriteFrame(upConn, straggler)
	time.Sleep(300 * time.Millisecond)

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var rec contract.TranscriptRecord
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rec); err != nil {
		t.Fatalf("bad last line %q: %v", lines[len(lines)-1], err)
	}
	if rec.Kind != "end" {
		t.Fatalf("the end record must stay last, got %q (%d lines)", rec.Kind, len(lines))
	}
}
