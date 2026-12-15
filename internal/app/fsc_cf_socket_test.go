// SPDX-License-Identifier: Apache-2.0
// The wave-6a socket batch: the computer format retrieval streams its
// header, record and // closure through the app's real fsc listener,
// paced by bare CRLFs (S2-7); a spaces line paces nothing and a
// spaces padded X aborts nothing over the wire; the direct and modem
// connection paths greet per path over TCP; a trailing partial
// printer command at connection close mints no receipt. The helper
// shapes follow e2e_fsc_test.go's socket walk: fscTalk's "L>"
// read-until cannot terminate a CF stream (the stream ends on // and
// carries no prompt until the next command), so these helpers read
// until an arbitrary suffix.
package app_test

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// cfBootPath boots a station with the fsc listener on the given
// connection path (the bootFSC shape with the path option).
func cfBootPath(t *testing.T, path string) (*app.Station, func()) {
	t.Helper()
	opts := app.Options{
		DataDir: t.TempDir(),
		FSCPath: path,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0", FSC: "127.0.0.1:0",
		},
	}
	return bootManual(t, opts)
}

// cfDial dials the fsc port with the usual deadline.
func cfDial(t *testing.T, st *app.Station) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", st.Addresses()["fsc"])
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	return conn
}

// cfRead reads from the socket until the answer carries the suffix.
func cfRead(t *testing.T, conn net.Conn, suffix string) string {
	t.Helper()
	buf := make([]byte, 4096)
	out := ""
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(out, suffix) {
		if time.Now().After(deadline) {
			t.Fatalf("the answer never reached %q, got %q", suffix, out)
		}
		n, err := conn.Read(buf)
		out += string(buf[:n])
		if err != nil {
			break
		}
	}
	if !strings.Contains(out, suffix) {
		t.Fatalf("the answer must carry %q, got %q", suffix, out)
	}
	return out
}

// cfSend writes one command line and reads until the suffix.
func cfSend(t *testing.T, conn net.Conn, line, suffix string) string {
	t.Helper()
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	return cfRead(t, conn, suffix)
}

// cfCRLF sends the bare pacing CRLF and reads one CRLF terminated
// chunk.
func cfCRLF(t *testing.T, conn net.Conn) string {
	t.Helper()
	if _, err := conn.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	return cfRead(t, conn, "\r\n")
}

// cfSilent proves one written line stays unanswered: a short read
// times out with no bytes (the bounded silence proof).
func cfSilent(t *testing.T, conn net.Conn, line string) {
	t.Helper()
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err == nil && n > 0 {
		t.Fatalf("%q must stay unanswered in both paced paths, got %q", line, string(buf[:n]))
	}
	if err != nil && !isTimeout(err) {
		t.Fatalf("the silence probe failed: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// cfTxnEnvelope wraps one fixed sale in the event envelope the fsc
// controller buffers (the deterministic wire content the CF tests
// assert against).
func cfTxnEnvelope() contract.Envelope {
	raw, err := json.Marshal(contract.Transaction{
		TransactionID: 22, FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		VolumeML: 12345, AmountMinor: 123450, UnitPriceMinor: 10000,
		Ts: "2027-01-05T14:30:00.000Z",
	})
	if err != nil {
		panic(err)
	}
	return contract.Envelope{V: 1, Type: "event.transaction", Data: raw}
}

// cfChecksum renders the two digit checksum of the line up to the
// slash that introduces the checksum.
func cfChecksum(line string) string {
	body := line[:strings.LastIndex(line, "/")]
	sum := 0
	for i := 0; i < len(body); i++ {
		sum += int(body[i])
	}
	return fmt.Sprintf("%02d", sum%100)
}

// cfLogin walks a fresh ethernet session to the privileged prompt.
func cfLogin(t *testing.T, st *app.Station) net.Conn {
	t.Helper()
	conn := cfDial(t, st)
	if out := cfRead(t, conn, "Password: "); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("the session must open at the remote gate, got %q", out)
	}
	for _, step := range []struct{ line, suffix string }{
		{"hello", "l>"},
		{"HELLO", "Password: "},
		{"hello", "L>"},
	} {
		if out := cfSend(t, conn, step.line, step.suffix); !strings.HasSuffix(out, step.suffix) {
			t.Fatalf("%q must reach %q, got %q", step.line, step.suffix, out)
		}
	}
	return conn
}

// TestFscSocketCFStreamsPacesAndCloses: the computer format retrieval
// over the real socket opens with the header and one record, a bare
// CRLF paces the // closure, and the prompt returns on the next
// command (S2-7).
func TestFscSocketCFStreamsPacesAndCloses(t *testing.T) {
	st, stop := cfBootPath(t, "ethernet")
	defer stop()
	st.FSC().Observe(cfTxnEnvelope())

	conn := cfLogin(t, st)
	defer conn.Close()
	out := cfSend(t, conn, "SHOW TRANSACTIONS CF", "\r\n")
	body := strings.TrimSuffix(strings.TrimPrefix(out, "SHOW TRANSACTIONS CF\r\n"), "\r\n")
	lines := strings.Split(body, "\r\n")
	if len(lines) != 2 {
		t.Fatalf("the command answer must carry the header and one record, got %q", out)
	}
	header, record := lines[0], lines[1]
	hparts := strings.Split(header, "/")
	if len(hparts) != 2 || hparts[0] != "bcfghijn" || hparts[1] != cfChecksum(header) {
		t.Fatalf("the header must carry the field codes and its checksum, got %q", header)
	}
	fields := strings.Split(record, "/")
	if len(fields) != 11 {
		t.Fatalf("the record must carry ten fields plus the checksum, got %q", record)
	}
	if fields[1] != "I" {
		t.Fatalf("the granted sale must carry termination I, got %q", record)
	}
	if fields[2] != "010520271430" {
		t.Fatalf("the record must carry the sale stamp, got %q", record)
	}
	if fields[3] != "0022" {
		t.Fatalf("the record must carry the transaction number, got %q", record)
	}
	if fields[6] != "0012345" {
		t.Fatalf("the record must carry the quantity, got %q", record)
	}
	if fields[10] != cfChecksum(record) {
		t.Fatalf("the record checksum must verify, got %q", record)
	}
	if got := cfCRLF(t, conn); got != "//\r\n" {
		t.Fatalf("the bare CRLF must pace the // closure, got %q", got)
	}
	if out := cfSend(t, conn, "SHOW SYSTEM", "L>"); !strings.HasSuffix(out, "L>") {
		t.Fatalf("the prompt must return on the next command, got %q", out)
	}
}

// TestFscSocketCFWhitespaceAndAbort: inside a paced stream a spaces
// line stays silent in the pacing path and a spaces padded X stays
// silent in the abort path; the bare X aborts with the backslash line
// and the stream is over.
func TestFscSocketCFWhitespaceAndAbort(t *testing.T) {
	st, stop := cfBootPath(t, "ethernet")
	defer stop()
	st.FSC().Observe(cfTxnEnvelope())

	conn := cfLogin(t, st)
	defer conn.Close()
	if out := cfSend(t, conn, "SHOW TRANS 22 CF", "\r\n"); !strings.Contains(out, "bcfghijn/27") {
		t.Fatalf("the second stream must open, got %q", out)
	}
	cfSilent(t, conn, "   ")
	cfSilent(t, conn, "  X")
	if _, err := conn.Write([]byte("X\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "\\\r\n" {
		t.Fatalf("the bare X must answer the backslash line, got %q (%v)", string(buf[:n]), err)
	}
}

// TestFscSocketDirectAndModemPaths: the direct path greets logged in
// at the > prompt and reaches the P> privileged prompt over TCP; the
// modem path greets at the password gate and prompts r> and R>.
func TestFscSocketDirectAndModemPaths(t *testing.T) {
	st, stop := cfBootPath(t, "direct")
	defer stop()
	conn := cfDial(t, st)
	defer conn.Close()
	if out := cfRead(t, conn, ">"); strings.Contains(out, "Password") {
		t.Fatalf("the direct path must skip the password gate, got %q", out)
	}
	if out := cfSend(t, conn, "HELLO", "Password: "); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("HELLO must ask the main password, got %q", out)
	}
	if out := cfSend(t, conn, "hello", "P>"); !strings.HasSuffix(out, "P>") {
		t.Fatalf("the direct privileged prompt must be P>, got %q", out)
	}
	if out := cfSend(t, conn, "SHOW SYSTEM", "P>"); !strings.Contains(out, "FSC3000 SIMULATOR") {
		t.Fatalf("the readouts must work on the direct path, got %q", out)
	}
	st2, stop2 := cfBootPath(t, "modem")
	defer stop2()
	conn2 := cfDial(t, st2)
	defer conn2.Close()
	if out := cfRead(t, conn2, "Password: "); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("the modem path must greet at the password gate, got %q", out)
	}
	if out := cfSend(t, conn2, "hello", "r>"); !strings.HasSuffix(out, "r>") {
		t.Fatalf("the modem normal prompt must be r>, got %q", out)
	}
	if out := cfSend(t, conn2, "HELLO", "Password: "); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("HELLO must ask the main password, got %q", out)
	}
	if out := cfSend(t, conn2, "hello", "R>"); !strings.HasSuffix(out, "R>") {
		t.Fatalf("the modem privileged prompt must be R>, got %q", out)
	}
}

// TestPrinterTrailingPartialCommandMintsNoReceipt: a connection that
// drops with a command still partial closes nothing (no receipt, no
// cut) at close.
func TestPrinterTrailingPartialCommandMintsNoReceipt(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	conn, err := net.Dial("tcp", st.Addresses()["printer"])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte{0x1B, 0x40, 'A', 0x0A, 0x1D}); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for st.Printer().Status().Lines < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the written bytes never reached the parser")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if stCuts := st.Printer().Status(); stCuts.Cuts != 0 || stCuts.Receipts != 0 {
		t.Fatalf("a trailing partial command must close nothing at drop: %+v", stCuts)
	}
}
