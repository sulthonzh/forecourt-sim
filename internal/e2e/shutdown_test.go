// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
)

// TestServeClosesClientConnectionsOnShutdown: a station that stops
// must close the client connections it accepted, not leave them
// hanging. Before the fix closeListeners closed the listeners only:
// an fcc subscriber, a device connection, a printer connection and
// the one at a time atg and fsc sessions all stayed open until the
// CLIENT hung up. A SIGTERM stop (docker stop, Ctrl+C) left TCP
// clients waiting forever, and the determinism test's own teardown
// raced its reader: under CPU starvation the test's conn.Close
// discarded frames the reader had not drained yet (18 vs 20 counted
// events), which is the flake this closure kills at the root.
func TestServeClosesClientConnectionsOnShutdown(t *testing.T) {
	rec := t.TempDir()
	st, err := app.Load("", app.Options{
		ClockMode: "manual", Seed: 2027, Scenario: "golden",
		Record: rec + "/t.ndjson",
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0", Payment: "127.0.0.1:0",
			Printer: "127.0.0.1:0", Control: "127.0.0.1:0",
			ATG: "127.0.0.1:0", FSC: "127.0.0.1:0",
		},
	})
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
	for len(st.Addresses()) < 7 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	addrs := st.Addresses()

	// the fcc subscriber (registered, so the sink exists)
	fcc := dialSub(t, st, addrs["fcc"])
	// a dispenser connection
	disp := dial(t, addrs["dispenser"])
	// a payment terminal connection
	pay := dial(t, addrs["payment"])
	// a printer connection
	printer, err := net.Dial("tcp", addrs["printer"])
	if err != nil {
		t.Fatal(err)
	}
	// the one at a time gauge session
	atg, err := net.Dial("tcp", addrs["atg"])
	if err != nil {
		t.Fatal(err)
	}
	// the one at a time fsc session (its greeting proves the session
	// is live)
	fsc, err := net.Dial("tcp", addrs["fsc"])
	if err != nil {
		t.Fatal(err)
	}
	fsc.SetReadDeadline(time.Now().Add(3 * time.Second))
	greet := make([]byte, 9) // "Password: "
	if _, err := io.ReadFull(fsc, greet); err != nil {
		t.Fatalf("fsc greeting: %v", err)
	}

	// every dialed connection must be accepted and REGISTERED
	// before the stop: a connection accepted but not yet registered
	// would meet the listener close as ECONNRESET or a timeout, not
	// the clean EOF this test asserts. The device connection gauges
	// are the registration proof (the fcc sink registered above, the
	// fsc session proved itself with its greeting).
	waitGauge := func(want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			resp, err := http.Get("http://" + addrs["control"] + "/metrics")
			if err == nil {
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if strings.Contains(string(body), want) {
					return
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("gauge never reached: %s", want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitGauge(`forecourt_sim_device_connections{listener="dispenser"} 1`)
	waitGauge(`forecourt_sim_device_connections{listener="payment"} 1`)
	waitGauge(`forecourt_sim_device_connections{listener="printer"} 1`)
	waitGauge(`forecourt_sim_device_connections{listener="atg"} 1`)

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return on cancel")
	}

	// every accepted connection must reach a clean EOF (after any
	// pending bytes) within three seconds of the stop.
	for name, conn := range map[string]net.Conn{
		"fcc": fcc.conn, "dispenser": disp.conn, "payment": pay.conn,
		"printer": printer, "atg": atg, "fsc": fsc,
	} {
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 512)
		for {
			n, rerr := conn.Read(buf)
			_ = n
			if rerr == nil {
				continue
			}
			if rerr == io.EOF {
				break
			}
			t.Fatalf("%s connection must close with EOF on shutdown, got: %v", name, rerr)
		}
	}
}
