// SPDX-License-Identifier: Apache-2.0
package app

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// bootShed boots a manual station with every JSON listener on an
// ephemeral port.
func bootShed(t *testing.T) (*Station, func()) {
	t.Helper()
	opts := Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0,
		Listen: Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0",
		},
	}
	st, err := Load("", opts)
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
	return st, func() {
		cancel()
		<-done
	}
}

// TestDeviceConnectionCapsShedAndCount: the 65th concurrent dispenser
// and printer connection is closed at once with no bytes and counted
// per listener.
func TestDeviceConnectionCapsShedAndCount(t *testing.T) {
	st, stop := bootShed(t)
	defer stop()
	addrs := st.Addresses()

	count := func(listener string) int {
		switch listener {
		case "dispenser":
			return st.dispConns.count()
		case "printer":
			return st.printConns.count()
		}
		return 0
	}
	for _, listener := range []string{"dispenser", "printer"} {
		holders := make([]net.Conn, server.MaxConns)
		for i := range holders {
			c, err := net.Dial("tcp", addrs[listener])
			if err != nil {
				t.Fatalf("%s holder %d: %v", listener, i, err)
			}
			holders[i] = c
		}
		deadline := time.Now().Add(3 * time.Second)
		for count(listener) < server.MaxConns {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the holding connections must be served, got %d", listener, count(listener))
			}
			time.Sleep(2 * time.Millisecond)
		}
		if got := st.m.shedCount(listener); got != 0 {
			t.Fatalf("%s: nothing is shed yet, got %d", listener, got)
		}

		over, err := net.Dial("tcp", addrs[listener])
		if err != nil {
			t.Fatalf("%s: the over-cap dial: %v", listener, err)
		}
		_ = over.SetReadDeadline(deadline)
		n, rerr := over.Read(make([]byte, 64))
		if n != 0 {
			t.Fatalf("%s: the shed connection must receive no bytes, got %d", listener, n)
		}
		if rerr == nil {
			t.Fatalf("%s: the shed connection must be closed at once", listener)
		}
		over.Close()
		for st.m.shedCount(listener) != 1 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the shed connection must be counted, got %d", listener, st.m.shedCount(listener))
			}
			time.Sleep(2 * time.Millisecond)
		}
		for _, c := range holders {
			c.Close()
		}
	}
	if got := st.m.shedCount("payment"); got != 0 {
		t.Fatalf("the payment listener must not shed anything, got %d", got)
	}
}
