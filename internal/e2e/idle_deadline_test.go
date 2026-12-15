// SPDX-License-Identifier: Apache-2.0
// The wall-clock idle deadlines (SEC-3): a silent client on a
// single-session port is dropped after the idle timeout, the port
// frees for the next session, the oplog carries one idle_timeout
// line, and the last-activity gauge tracks the read path.
package e2e_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/atg"
	"github.com/sulthonzh/forecourt-sim/internal/fsc"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// syncBuffer is the race-safe oplog sink: the station's background
// goroutines write the buffer while the test polls it, so every read
// and write holds the lock (the internal/cli opCapture precedent).
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// bootIdle boots a whole station with the gauge and the command line
// listeners, a captured oplog, and the idle deadlines shortened.
func bootIdle(t *testing.T) (*app.Station, *syncBuffer, func()) {
	t.Helper()
	oldFSC := fsc.ReadIdleTimeout
	oldATG := atg.ReadIdleTimeout
	fsc.ReadIdleTimeout = 400 * time.Millisecond
	atg.ReadIdleTimeout = 400 * time.Millisecond
	t.Cleanup(func() { fsc.ReadIdleTimeout = oldFSC; atg.ReadIdleTimeout = oldATG })

	dir := t.TempDir()
	buf := &syncBuffer{}
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, DataDir: dir,
		ATGProfile: "tls2",
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0", ATG: "127.0.0.1:0", FSC: "127.0.0.1:0",
		},
		Log: oplog.New(buf),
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
	for len(st.Addresses()) < 7 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return st, buf, func() {
		cancel()
		<-done
	}
}

// readUntilClose reads until the server closes the connection; a
// timeout there means the server never dropped it.
func readUntilClose(t *testing.T, conn net.Conn, what string) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 512)
	for {
		if _, err := conn.Read(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatalf("%s must drop a silent session: no close within 3s", what)
			}
			return
		}
	}
}

// TestIdleDeadlineDropsSilentSessions: a client that connects and
// sends nothing loses the session at the idle deadline on both
// single-session ports, one idle_timeout oplog line fires per drop,
// and the port serves the next client afterwards.
func TestIdleDeadlineDropsSilentSessions(t *testing.T) {
	st, buf, stop := bootIdle(t)
	defer stop()
	addrs := st.Addresses()

	fc, err := net.Dial("tcp", addrs["fsc"])
	if err != nil {
		t.Fatal(err)
	}
	_ = fc.SetDeadline(time.Now().Add(5 * time.Second))
	greet := make([]byte, 512)
	if _, err := readGreeting(fc, greet, "Password: "); err != nil {
		t.Fatalf("fsc greeting: %v", err)
	}
	readUntilClose(t, fc, "the fsc port")
	fc.Close()

	ac, err := net.Dial("tcp", addrs["atg"])
	if err != nil {
		t.Fatal(err)
	}
	readUntilClose(t, ac, "the atg port")
	ac.Close()

	deadline := time.Now().Add(2 * time.Second)
	for strings.Count(buf.String(), "idle_timeout") < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("one idle_timeout line per drop must reach the oplog:\n%s", buf.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(buf.String(), `"listener":"fsc"`) || !strings.Contains(buf.String(), `"listener":"atg"`) {
		t.Fatalf("the idle_timeout lines must carry the listener:\n%s", buf.String())
	}

	// the port freed: a fresh fsc session gets its greeting again
	fc2, err := net.Dial("tcp", addrs["fsc"])
	if err != nil {
		t.Fatal(err)
	}
	defer fc2.Close()
	_ = fc2.SetDeadline(time.Now().Add(5 * time.Second))
	greet2 := make([]byte, 512)
	if _, err := readGreeting(fc2, greet2, "Password: "); err != nil {
		t.Fatalf("the port must serve the next session after the drop: %v", err)
	}
	// and a fresh atg session answers a request
	ac2, err := net.Dial("tcp", addrs["atg"])
	if err != nil {
		t.Fatal(err)
	}
	defer ac2.Close()
	_ = ac2.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := ac2.Write([]byte("\x01i20100\x03")); err != nil {
		t.Fatal(err)
	}
	if _, err := readETX(ac2); err != nil {
		t.Fatalf("the gauge must answer after the drop: %v", err)
	}
}

func readGreeting(conn net.Conn, buf []byte, suffix string) (int, error) {
	total := 0
	for {
		n, err := conn.Read(buf[total:])
		total += n
		if strings.Contains(string(buf[:total]), suffix) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

func readETX(conn net.Conn) ([]byte, error) {
	var out []byte
	buf := make([]byte, 512)
	for {
		n, err := conn.Read(buf)
		out = append(out, buf[:n]...)
		if bytes.ContainsRune(out, 0x03) {
			return out, nil
		}
		if err != nil {
			if err == io.EOF {
				return out, err
			}
			return out, err
		}
	}
}

// TestLastActivityGaugeMoves: the last-activity gauge carries the
// wall-clock second of the last completed read per listener, and a
// silent port's gauge never moves (R17).
func TestLastActivityGaugeMoves(t *testing.T) {
	st, _, stop := bootIdle(t)
	defer stop()
	addrs := st.Addresses()

	body := scrapeMetricsHTTP(t, addrs["control"])
	m := regexpLastActivity("fsc").FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no last-activity line for fsc in the scrape:\n%s", body)
	}
	if m[1] != "0" {
		t.Fatalf("a port with no completed read must read 0, got %s", m[1])
	}

	fc, err := net.Dial("tcp", addrs["fsc"])
	if err != nil {
		t.Fatal(err)
	}
	defer fc.Close()
	_ = fc.SetDeadline(time.Now().Add(5 * time.Second))
	greet := make([]byte, 512)
	if _, err := readGreeting(fc, greet, "Password: "); err != nil {
		t.Fatalf("fsc greeting: %v", err)
	}
	if _, err := fc.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 512)
	if _, err := readGreeting(fc, out, ">"); err != nil {
		t.Fatalf("the login must answer: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	now := time.Now().Unix()
	for {
		body := scrapeMetricsHTTP(t, addrs["control"])
		m := regexpLastActivity("fsc").FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no last-activity line for fsc in the scrape:\n%s", body)
		}
		if v := parseInt(t, m[1]); v > 0 && v <= now+1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the last-activity gauge must carry a recent wall-clock second after a read, got %s", m[1])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func regexpLastActivity(listener string) *regexp.Regexp {
	return regexp.MustCompile(`forecourt_sim_last_activity_seconds\{listener="` + listener + `"\} ([0-9]+)`)
}

func parseInt(t *testing.T, s string) int64 {
	t.Helper()
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatalf("bad gauge value %q: %v", s, err)
	}
	return v
}
