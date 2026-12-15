// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestRecorderStopsCleanlyOnSignals mirrors the station's signal
// test for the recorder: SIGINT and SIGTERM must end the proxy (exit
// code 0, the proxy_stopped event) and the transcript must close
// with its end record, so a Ctrl+C capture stays replayable. The
// station side has carried this test since the signal wiring; the
// recorder side had none. The protect channel notifies on the same
// signal the subtest sends so a dropped signal fails the subtest
// instead of killing the test binary.
func TestRecorderStopsCleanlyOnSignals(t *testing.T) {
	// a stub upstream that stays quiet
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
			c.Close()
		}
	}()

	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		sig := sig
		t.Run(sigName(sig), func(t *testing.T) {
			// pre-bind a port to know it, drop it, run the recorder on it
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			known := l.Addr().String()
			l.Close()

			out := filepath.Join(t.TempDir(), "capture.ndjson")
			protect := make(chan os.Signal, 1)
			signal.Notify(protect, sig)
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
				code, rerr := runRecorder([]string{
					"-listen", known, "-target", up.Addr().String(),
					"-out", out, "-endpoint", "fcc",
				})
				done <- outcome{code, rerr}
			}()
			requireOpEvent(t, opLine(t, capture.ch), "proxy_listening")

			syscall.Kill(syscall.Getpid(), sig)
			select {
			case got := <-done:
				if got.code != 0 || got.err != nil {
					t.Fatalf("%s: recorder: code %d, err %v", t.Name(), got.code, got.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: runRecorder did not return (the signal must end the proxy, not the process)", t.Name())
			}
			records := transcriptRecords(t, out)
			if len(records) < 2 {
				t.Fatalf("the transcript must carry the header and the end record, got %d records", len(records))
			}
			if kind, _ := records[len(records)-1]["kind"].(string); kind != "end" {
				t.Fatalf("the transcript must close with the end record, got %v", records[len(records)-1])
			}
			requireOpEvent(t, opLine(t, capture.ch), "proxy_stopped")
		})
	}
}
