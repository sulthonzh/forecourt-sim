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

// TestRecorderStopsCleanlyOnInterrupt mirrors the station's
// interrupt test for the recorder: SIGINT must end the proxy (exit
// code 0, the proxy_stopped event) and the transcript must close
// with its end record, so a Ctrl+C capture stays replayable. The
// station side has carried this test since the signal wiring; the
// recorder side had none.
func TestRecorderStopsCleanlyOnInterrupt(t *testing.T) {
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

	// pre-bind a port to know it, drop it, run the recorder on it
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	known := l.Addr().String()
	l.Close()

	out := filepath.Join(t.TempDir(), "capture.ndjson")
	protect := make(chan os.Signal, 1)
	signal.Notify(protect, syscall.SIGINT)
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

	syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	select {
	case got := <-done:
		if got.code != 0 || got.err != nil {
			t.Fatalf("recorder on interrupt: code %d, err %v", got.code, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runRecorder did not return on SIGINT (the signal must end the proxy, not the process)")
	}
	records := transcriptRecords(t, out)
	if len(records) < 2 {
		t.Fatalf("the transcript must carry the header and the end record, got %d records", len(records))
	}
	if kind, _ := records[len(records)-1]["kind"].(string); kind != "end" {
		t.Fatalf("the transcript must close with the end record, got %v", records[len(records)-1])
	}
	requireOpEvent(t, opLine(t, capture.ch), "proxy_stopped")
}
