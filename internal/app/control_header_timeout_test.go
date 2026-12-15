// SPDX-License-Identifier: Apache-2.0
package app

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// TestControlReadHeaderTimeout pins the control plane's header
// deadline: a connection that sends a request line and then never
// completes its headers must not hold its goroutine forever. The
// rate limiter only sees completed requests, so a slow-header
// connection sits outside every bound the plane has; the deadline
// is what closes it. The station boots with all five listeners so
// the test observes Serve exactly as the binary runs it.
func TestControlReadHeaderTimeout(t *testing.T) {
	old := controlReadTimeout
	controlReadTimeout = 100 * time.Millisecond
	t.Cleanup(func() { controlReadTimeout = old })

	st, err := Load("", Options{
		ClockMode: "manual",
		Listen: Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0", Payment: "127.0.0.1:0",
			Printer: "127.0.0.1:0", Control: "127.0.0.1:0",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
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
	defer func() { cancel(); <-done }()
	addr := st.Addresses()["control"]

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The request line alone: the blank line that ends the headers
	// never arrives, so the header deadline is the only thing that
	// can end this exchange.
	if _, err := conn.Write([]byte("GET /healthz HTTP/1.1\r\n")); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var got []byte
	buf := make([]byte, 256)
	for {
		n, rerr := conn.Read(buf)
		got = append(got, buf[:n]...)
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			t.Fatalf("read: %v (the connection must close once the header deadline passes; received so far: %q)", rerr, got)
		}
	}
	// The server may answer 408 before closing, or close at once:
	// both shapes satisfy the deadline. Anything else is a bug.
	if len(got) > 0 && !strings.HasPrefix(string(got), "HTTP/1.1 408") {
		t.Fatalf("unexpected bytes before close: %q", got)
	}
}

// TestControlReadTimeoutDefault pins the shipped default (audit round 2,
// finding 3): ten seconds, wired into both ReadHeaderTimeout and
// ReadTimeout. The mechanism test above proves the deadline fires with an
// injected fast value; this test fails the day the shipped value drifts.
func TestControlReadTimeoutDefault(t *testing.T) {
	if controlReadTimeout != 10*time.Second {
		t.Fatalf("controlReadTimeout default: want 10s, got %s", controlReadTimeout)
	}
}
