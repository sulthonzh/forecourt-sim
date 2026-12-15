// SPDX-License-Identifier: Apache-2.0
// The fleet controller command line end to end: the terminal session
// over the FSC listener of a whole station, a manager pump-on sale
// retrieved in computer format, and the separation from the control
// plane.
package e2e_test

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// bootFSC boots a station with the tank gauge and the fleet
// controller command line listeners on ephemeral loopback ports.
func bootFSC(t *testing.T) (*app.Station, func()) {
	t.Helper()
	dir := t.TempDir()
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, DataDir: dir,
		ATGProfile: "tls2",
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0", ATG: "127.0.0.1:0", FSC: "127.0.0.1:0",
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
	for len(st.Addresses()) < 7 {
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

// fscConn dials the fleet controller command line socket.
func fscConn(t *testing.T, st *app.Station) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", st.Addresses()["fsc"])
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	return conn
}

// fscRead reads from the socket until the answer carries the wanted
// suffix.
func fscRead(t *testing.T, conn net.Conn, suffix string) string {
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

// fscSend writes one command line and reads the answer.
func fscSend(t *testing.T, conn net.Conn, line, suffix string) string {
	t.Helper()
	if _, err := conn.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	return fscRead(t, conn, suffix)
}

// fscLogin walks a fresh session from the remote gate to the
// privileged prompt.
func fscLogin(t *testing.T, st *app.Station) net.Conn {
	t.Helper()
	conn := fscConn(t, st)
	if out := fscRead(t, conn, "Password: "); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("the session must open at the remote gate, got %q", out)
	}
	if out := fscSend(t, conn, "hello", "l>"); !strings.HasSuffix(out, "l>") {
		t.Fatalf("the remote login must reach l>, got %q", out)
	}
	fscSend(t, conn, "HELLO", "Password: ")
	if out := fscSend(t, conn, "hello", "L>"); !strings.HasSuffix(out, "L>") {
		t.Fatalf("the main password must reach L>, got %q", out)
	}
	return conn
}

// fscCRLF sends the bare CRLF line the paced computer format stream
// advances on.
func fscCRLF(t *testing.T, conn net.Conn) string {
	t.Helper()
	if _, err := conn.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	return fscRead(t, conn, "\r\n")
}

// fscChecksum renders the two digit checksum of the line up to the
// slash that introduces the checksum, the way the guide's worked
// example sums it.
func fscChecksum(line string) string {
	body := line[:strings.LastIndex(line, "/")]
	sum := 0
	for i := 0; i < len(body); i++ {
		sum += int(body[i])
	}
	return fmt.Sprintf("%02d", sum%100)
}

// TestFscLoginAndLockout: the gates work over the wire and six bad
// password entries suspend the login for thirty virtual minutes.
func TestFscLoginAndLockout(t *testing.T) {
	st, stop := bootFSC(t)
	defer stop()
	conn := fscLogin(t, st)
	if out := fscSend(t, conn, "BYE", "LOGOUT"); !strings.Contains(out, "LOGOUT") {
		t.Fatalf("BYE must log out, got %q", out)
	}
	conn.Close()

	// Six bad entries suspend; even the right password stays shut.
	conn = fscConn(t, st)
	fscRead(t, conn, "Password: ")
	for i := 0; i < 5; i++ {
		if out := fscSend(t, conn, "wrong", "Password: "); !strings.HasSuffix(out, "Password: ") {
			t.Fatalf("bad entry %d must re-ask the password, got %q", i+1, out)
		}
	}
	if out := fscSend(t, conn, "wrong", "LOGIN SUSPENDED FOR 30 MINUTES"); !strings.Contains(out, "LOGIN SUSPENDED FOR 30 MINUTES") {
		t.Fatalf("the sixth bad entry must suspend the login, got %q", out)
	}
	if out := fscSend(t, conn, "hello", "LOGIN SUSPENDED FOR 30 MINUTES"); !strings.Contains(out, "LOGIN SUSPENDED FOR 30 MINUTES") {
		t.Fatalf("the right password must stay suspended, got %q", out)
	}
	conn.Close()
}

// TestFscSaleThroughCF: the manager pump-on authorises the fuelling
// point, the control plane runs the sale, and the privileged computer
// format retrieval streams the record: the header and the first
// record ride the command answer, the bare CRLF paces the close, the
// termination is the manager code and the checksum verifies.
func TestFscSaleThroughCF(t *testing.T) {
	st, stop := bootFSC(t)
	defer stop()
	// the subscriber confirms the transaction event left the
	// controller service before the retrieval runs
	pos := dialSub(t, st, st.Addresses()["fcc"])

	conn := fscLogin(t, st)
	if out := fscSend(t, conn, "SET PUMP ON 1", "PUMP 1 ON"); !strings.Contains(out, "PUMP 1 ON") {
		t.Fatalf("SET PUMP ON must confirm, got %q", out)
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	env := pos.readEvent("event.transaction")
	var txn contract.Transaction
	decodeData(t, env, &txn)

	// the sale lands in the command line buffer exactly once, though
	// the capture hook and the frame hook both observed it
	out := fscSend(t, conn, "SHOW TRANSACTIONS CF", "\r\n")
	body := strings.TrimSuffix(strings.TrimPrefix(out, "SHOW TRANSACTIONS CF\r\n"), "\r\n")
	lines := strings.Split(body, "\r\n")
	if len(lines) != 2 {
		t.Fatalf("the command answer must carry the header and one record, got %q", out)
	}
	header, record := lines[0], lines[1]
	hparts := strings.Split(header, "/")
	if len(hparts) != 2 || hparts[0] != "bcfghijn" || hparts[1] != fscChecksum(header) {
		t.Fatalf("the header must carry the field codes and its checksum, got %q", header)
	}
	fields := strings.Split(record, "/")
	if len(fields) != 11 {
		t.Fatalf("the record must carry ten fields plus the checksum, got %q", record)
	}
	if fields[1] != "Z" {
		t.Fatalf("the manager sale must carry termination Z, got %q", record)
	}
	if fields[2] != "010120270000" {
		t.Fatalf("the record must carry the virtual clock stamp, got %q", record)
	}
	if fields[6] != fmt.Sprintf("%07d", txn.VolumeML) {
		t.Fatalf("the record quantity must match the sale %d, got %q", txn.VolumeML, record)
	}
	if fields[10] != fscChecksum(record) {
		t.Fatalf("the record checksum must verify, got %q", record)
	}
	if out := fscCRLF(t, conn); out != "//\r\n" {
		t.Fatalf("the bare CRLF must pace the close, got %q", out)
	}
	if out := fscCRLF(t, conn); !strings.HasSuffix(out, "\r\nL>") {
		t.Fatalf("the session must return to its privileged prompt, got %q", out)
	}
	conn.Close()
	pos.conn.Close()
}

// TestFscPortNeverSpeaksHTTP: an HTTP request on the command line
// port gets no HTTP answer, only the unknown command line, and the
// control plane state does not move.
func TestFscPortNeverSpeaksHTTP(t *testing.T) {
	st, stop := bootFSC(t)
	defer stop()
	before := deviceFingerprint(t, st)

	conn := fscLogin(t, st)
	out := fscSend(t, conn, "GET /devices HTTP/1.1", "L>")
	if out != "GET /devices HTTP/1.1\r\nUNKNOWN COMMAND\r\nL>" {
		t.Fatalf("the command line port must answer only the unknown command line, got %q", out)
	}
	conn.Close()

	if after := deviceFingerprint(t, st); after != before {
		t.Fatal("an HTTP word on the command line port must not move the station state")
	}
}

// TestFscControlWordsChangeNothing: control plane words typed as
// commands answer the unknown command line and leave the station
// state untouched; the configuration SET commands leave the core
// fingerprint unchanged. SET PUMP ON is not in this batch: it moves
// the fuelling point through the sanctioned authorise route, and the
// sale test asserts that effect positively.
func TestFscControlWordsChangeNothing(t *testing.T) {
	st, stop := bootFSC(t)
	defer stop()
	before := deviceFingerprint(t, st)

	conn := fscLogin(t, st)
	for _, word := range []string{
		"request.authorise", "POST /actions", `{"type":"authorise"}`,
		"DELIVERY FP1 5000", "SHOW USERS",
	} {
		out := fscSend(t, conn, word, "UNKNOWN COMMAND")
		if !strings.Contains(out, "UNKNOWN COMMAND") {
			t.Fatalf("%q must be unknown on the command line, got %q", word, out)
		}
	}
	for _, set := range []string{
		"SET TANK 1 1 5000000 1000000",
		"SET NETWORK 10.0.0.9 4000",
		"SET IP 192.168.1.6 7777",
		"SET PASSWORD X Y",
		"CONFIGURE PCT 1 POS 1 25",
	} {
		fscSend(t, conn, set, "\r\n")
	}
	conn.Close()

	if after := deviceFingerprint(t, st); after != before {
		t.Fatal("the command line words and every SET must not move the station state")
	}
}

// TestFscTransactionBufferRespectsRestore: a station restore rewinds
// the core's transaction sequence, so the FSC buffer must not keep
// the transactions of the abandoned timeline: their reused numbers
// would be swallowed by the dedupe and SHOW TRANSACTIONS would answer
// with the pre-restore records.
func TestFscTransactionBufferRespectsRestore(t *testing.T) {
	st, stop := bootFSC(t)
	defer stop()
	pos := dialSub(t, st, st.Addresses()["fcc"])

	conn := fscLogin(t, st)

	// sale drives one complete manager sale: the pump on, the nozzle
	// lift, the clock advance, the transaction event read back (which
	// also synchronises the asynchronous delivery), then the clear
	// that returns the fuelling point to idle for the next sale.
	sale := func() {
		t.Helper()
		if out := fscSend(t, conn, "SET PUMP ON 1", "PUMP 1 ON"); !strings.Contains(out, "PUMP 1 ON") {
			t.Fatalf("SET PUMP ON must confirm, got %q", out)
		}
		control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
		advance := int64(20000)
		control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
		env := pos.readEvent("event.transaction")
		var txn contract.Transaction
		decodeData(t, env, &txn)
		control(t, st, "POST", "/actions", contract.Action{Type: "clear", FuellingPoint: "FP1"})
	}

	// transaction 1 at the default ten litre preset, then the snapshot
	sale()
	snap := control(t, st, "POST", "/snapshots", map[string]any{"name": "fscbuf"})
	id := snap["id"].(string)

	// the abandoned timeline: a second transaction at a five litre
	// preset the CONFIGURE command wrote
	if out := fscSend(t, conn, "CONFIGURE PCT 1 POS 1 5", "CONFIGURED"); !strings.Contains(out, "CONFIGURED") {
		t.Fatalf("CONFIGURE must confirm, got %q", out)
	}
	sale()

	// the restore rewinds the core; the new timeline reuses
	// transaction number 2 at the same five litre preset
	control(t, st, "POST", "/reset", map[string]any{"snapshot_id": id})
	sale()

	// the buffer must hold only the new timeline's transaction: one
	// record, five litres, termination Z
	out := fscSend(t, conn, "SHOW TRANSACTIONS CF", "\r\n")
	body := strings.TrimSuffix(strings.TrimPrefix(out, "SHOW TRANSACTIONS CF\r\n"), "\r\n")
	lines := strings.Split(body, "\r\n")
	if len(lines) != 2 {
		t.Fatalf("the restored timeline must answer exactly one record, got %q", out)
	}
	fields := strings.Split(lines[1], "/")
	if len(fields) != 11 || fields[1] != "Z" {
		t.Fatalf("the record must be a manager sale, got %q", lines[1])
	}
	if fields[6] != "0005000" {
		t.Fatalf("the record must carry the new five litre sale, got %q", lines[1])
	}
	_ = fscCRLF(t, conn)
	pos.conn.Close()
}
