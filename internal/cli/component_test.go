// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestComponentServesAndStops pins RUNBOOK Task 13: the
// single-device subcommands. Nothing ever ran them (audit round 3,
// finding 9: runComponent sat at zero coverage). The dispenser
// component must answer request.get_status on its own port and
// end cleanly on SIGTERM, the way the station does.
func TestComponentServesAndStops(t *testing.T) {
	protect := make(chan os.Signal, 1)
	signal.Notify(protect, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(protect) })

	capture := &opCapture{ch: make(chan string, 64)}
	orig := stderrWriter
	setStderr(capture)
	t.Cleanup(func() { setStderr(orig) })

	type outcome struct {
		code int
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		code, err := runComponent([]string{
			"-addr", "127.0.0.1:17810",
			"-control-addr", "127.0.0.1:17811",
		}, components["dispenser"])
		done <- outcome{code, err}
	}()
	requireOpEvent(t, opLine(t, capture.ch), "station_listening")

	// the documented status probe: request.get_status over TCP
	conn, err := net.Dial("tcp", "127.0.0.1:17810")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	env := contract.Envelope{V: 1, Type: "request.get_status", ID: "d1",
		Ts: "2027-01-01T00:00:00.000Z", Data: []byte(`{"dispenser":"FP1"}`)}
	if err := server.WriteFrame(conn, env); err != nil {
		t.Fatal(err)
	}
	got, err := server.ReadFrame(bufio.NewReader(conn))
	if err != nil {
		t.Fatal(err)
	}
	var rd contract.ResponseData
	if err := json.Unmarshal(got.Data, &rd); err != nil {
		t.Fatal(err)
	}
	if !rd.OK {
		t.Fatalf("component get_status: %+v", rd.Error)
	}
	var ds contract.DispenserStatus
	if err := json.Unmarshal(rd.Result, &ds); err != nil {
		t.Fatal(err)
	}
	if ds.Dispenser != "FP1" || ds.State != "IDLE" {
		t.Fatalf("component status: %+v", ds)
	}

	syscall.Kill(syscall.Getpid(), syscall.SIGTERM)
	select {
	case got := <-done:
		if got.code != 0 || got.err != nil {
			t.Fatalf("component serve: code %d, err %v", got.code, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runComponent did not return (the signal must end Serve, not the process)")
	}
	requireOpEvent(t, opLine(t, capture.ch), "station_stopped")
}
