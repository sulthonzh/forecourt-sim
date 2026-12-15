// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"strings"
	"testing"
)

// The SHOW command tests: the system, tank, pump, transaction,
// network and IP readouts work at the normal prompt, the CF
// transaction retrieval needs the privileged prompt, and the fixed
// readout values follow the documented conventions.

// showBody feeds one command to a logged in session and returns the
// CRLF terminated answer body without the echo and the prompt.
func showBody(t *testing.T, s *Session, line string) string {
	t.Helper()
	out := string(s.Feed(line))
	if !strings.HasPrefix(out, line+"\r\n") {
		t.Fatalf("%q: the answer must echo the line first, got %q", line, out)
	}
	body := strings.TrimPrefix(out, line+"\r\n")
	prompt := s.prompt()
	if !strings.HasSuffix(body, prompt) {
		t.Fatalf("%q: the body must end with the prompt %q, got %q", line, prompt, body)
	}
	return strings.TrimSuffix(body, prompt)
}

// TestShowSystem: the system readout answers at the normal prompt
// with the fixed conventions: the simulator version line, the
// virtual clock stamp with System ON, no enabled network, one PCT
// with one position per fuelling point and no low tanks.
func TestShowSystem(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	want := "FSC3000 SIMULATOR VERSION 1.0\r\n" +
		"JAN 01,2027 12:00 AM System ON\r\n" +
		"ENABLED NETWORK(S): NONE\r\n" +
		"INSTALLED PCT(S): PCT 1, POSITIONS: 1\r\n" +
		"LOW TANKS: NONE\r\n"
	if got := showBody(t, s, "SHOW SYSTEM"); got != want {
		t.Fatalf("SHOW SYSTEM mismatch:\n got %q\nwant %q", got, want)
	}
}

// TestShowTank: the tank readout prints every tank with its product,
// quantity, capacity and low level from the controller tank table.
func TestShowTank(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	want := "TANK #1 DIESEL QUANTITY: 20000.0 CAPACITY: 20000.0 LOW LEVEL: 0.0\r\n"
	if got := showBody(t, s, "SH TANK"); got != want {
		t.Fatalf("SH TANK mismatch:\n got %q\nwant %q", got, want)
	}
}

// TestShowPump: the pump readout pins the documented conventions:
// 100 pulses per unit, sentry off, the 5/60/60/30 timers and a max
// fuel of 10 units; an unconfigured pump number is refused.
func TestShowPump(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	want := "PCT 1 POSITION 1 PUMP #1\r\n" +
		"FUEL TYPE CODE 1: DIESEL\r\n" +
		"TANK#: 1\r\n" +
		"PULSES PER LITRE: 100\r\n" +
		"ABSOLUTE MAX QUANTITY: 10 LITRE\r\n" +
		"PUMP INACTIVE\r\n" +
		"TOTALS: 0.0\r\n" +
		"TOTALIZER: 0.0 LITRE\r\n" +
		"PUMP SENTRY: DISABLED\r\n" +
		"***PUMP TIMEOUTS***\r\n" +
		"TOTAL FUELING TIMEOUT (MIN): 5\r\n" +
		"PUMP HANDLE TIME-OUT (SEC): 60\r\n" +
		"FIRST PULSE TIME-OUT (SEC): 60\r\n" +
		"MISSING PULSE TIME-OUT (SEC): 30\r\n"
	if got := showBody(t, s, "SHOW PUMP 1"); got != want {
		t.Fatalf("SHOW PUMP 1 mismatch:\n got %q\nwant %q", got, want)
	}
	if got := showBody(t, s, "SHOW PUMP 9"); got != "PUMP 9 NOT CONFIGURED\r\n" {
		t.Fatalf("an unconfigured pump must be refused, got %q", got)
	}
}

// TestShowTransaction: the single transaction readout prints the
// buffered record in the display field order; the TRANS abbreviation
// reaches the same record and an unknown number is refused.
func TestShowTransaction(t *testing.T) {
	s, c, _ := newTestSession(t)
	s.Feed("hello")
	c.Observe(txnEnvelope(7))
	want := "SEQUENCE #: 1\r\n" +
		"TRANSACTION #: 7\r\n" +
		"REASON FOR TERMINATION: NORMAL\r\n" +
		"DATE: JAN 01,2027\r\n" +
		"TIME: 12:00 AM\r\n" +
		"FUELTYPE: DIESEL\r\n" +
		"PUMP#: 1\r\n" +
		"QUANTITY: 10.000\r\n" +
		"PRICE PER LITRE: 10000\r\n" +
		"TOTAL: 100000\r\n" +
		"RECEIPT: NOT ISSUED\r\n"
	if got := showBody(t, s, "SHOW TRANSACTION 7"); got != want {
		t.Fatalf("SHOW TRANSACTION 7 mismatch:\n got %q\nwant %q", got, want)
	}
	if got := showBody(t, s, "SH TRANS 7"); got != want {
		t.Fatalf("SH TRANS 7 must reach the same record, got %q", got)
	}
	if got := showBody(t, s, "SHOW TRANSACTION 8"); got != "TRANSACTION 8 NOT FOUND\r\n" {
		t.Fatalf("an unknown transaction must be refused, got %q", got)
	}
}

// TestShowTransactionsList: the plural readout lists the buffer in
// arrival order and answers NO TRANSACTIONS when the buffer is empty.
func TestShowTransactionsList(t *testing.T) {
	s, c, _ := newTestSession(t)
	s.Feed("hello")
	if got := showBody(t, s, "SHOW TRANSACTIONS"); got != "NO TRANSACTIONS\r\n" {
		t.Fatalf("an empty buffer must answer NO TRANSACTIONS, got %q", got)
	}
	c.Observe(txnEnvelope(7))
	c.Observe(txnEnvelope(9))
	want := "TRANSACTIONS: 2\r\n" +
		"SEQUENCE 1 TRANSACTION 7 PUMP 1 TERMINATION I\r\n" +
		"SEQUENCE 2 TRANSACTION 9 PUMP 1 TERMINATION I\r\n"
	if got := showBody(t, s, "SHOW TRANSACTIONS"); got != want {
		t.Fatalf("SHOW TRANSACTIONS mismatch:\n got %q\nwant %q", got, want)
	}
}

// TestShowTransactionsCF: the CF retrieval needs the privileged
// prompt, opens with the header and the first record and paces one
// record per computer CRLF; a WHERE time condition filters.
func TestShowTransactionsCF(t *testing.T) {
	s, c, _ := newTestSession(t)
	s.Feed("hello")
	c.Observe(txnEnvelope(7))
	if got := showBody(t, s, "SHOW TRANSACTIONS CF"); got != "PRIVILEGED ACCESS REQUIRED\r\n" {
		t.Fatalf("CF must be refused at the normal prompt, got %q", got)
	}
	s.Feed("HELLO")
	s.Feed("hello")
	out := string(s.Feed("SHOW TRANSACTIONS CF"))
	want := "SHOW TRANSACTIONS CF\r\n" + cfHeader() + cfRecord(1, termOf(testTxn(7)), testTxn(7), 1, 1)
	if out != want {
		t.Fatalf("CF open mismatch:\n got %q\nwant %q", out, want)
	}
	if out := string(s.Feed("")); out != "//\r\n" {
		t.Fatalf("the stream must close with // after the last record, got %q", out)
	}

	out = string(s.Feed("SHOW TRANSACTIONS WH TIM>0:06 AM CF"))
	if out != "SHOW TRANSACTIONS WH TIM>0:06 AM CF\r\n"+cfHeader()+"//\r\n" {
		t.Fatalf("a matching nothing query must answer the header and // only, got %q", out)
	}
	if out := string(s.Feed("")); out != "\r\nL>" {
		t.Fatalf("the prompt must return after the empty stream, got %q", out)
	}

	out = string(s.Feed("SH TRANS WH TIM=12:00 AM CF"))
	if out != "SH TRANS WH TIM=12:00 AM CF\r\n"+cfHeader()+cfRecord(1, termOf(testTxn(7)), testTxn(7), 1, 1) {
		t.Fatalf("the filtered CF stream must carry the matching record, got %q", out)
	}
	if out := string(s.Feed("")); out != "//\r\n" {
		t.Fatalf("the filtered stream must close with //, got %q", out)
	}
}

// TestShowTransactionSingleCF: the single transaction form with the
// CF suffix streams only the named transaction's record, even with
// other transactions in the buffer.
func TestShowTransactionSingleCF(t *testing.T) {
	s, c, _ := newTestSession(t)
	s.Feed("hello")
	c.Observe(txnEnvelope(7))
	c.Observe(txnEnvelope(9))
	s.Feed("HELLO")
	s.Feed("hello")
	out := string(s.Feed("SHOW TRANS 9 CF"))
	want := "SHOW TRANS 9 CF\r\n" + cfHeader() + cfRecord(1, termOf(testTxn(9)), testTxn(9), 1, 1)
	if out != want {
		t.Fatalf("the single CF stream must carry transaction 9 only:\n got %q\nwant %q", out, want)
	}
	if out := string(s.Feed("")); out != "//\r\n" {
		t.Fatalf("the single record stream must close with //, got %q", out)
	}
}

// TestShowNetwork: the network readout answers the FSC owned host
// configuration with its defaults: nothing configured, 15 s timeout,
// 500 max quantity.
func TestShowNetwork(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	want := "PRIMARY HOST IP ADDRESS: NOT CONFIGURED\r\n" +
		"PRIMARY HOST PORT: NOT CONFIGURED\r\n" +
		"HOST AUTHORIZATION TIMEOUT (SECS): 15\r\n" +
		"MAX QUANTITY IF HOST DOWN AUTHS ALLOWED: 500\r\n" +
		"SEND TRANSACTIONS TO HOST: NO\r\n"
	if got := showBody(t, s, "SHOW NETWORK"); got != want {
		t.Fatalf("SHOW NETWORK mismatch:\n got %q\nwant %q", got, want)
	}
}

// TestShowIP: the IP readout answers the DHCP default with port
// 10001.
func TestShowIP(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	want := "DHCP: ON\r\nCA IP PORT: 10001\r\n"
	if got := showBody(t, s, "SHOW IP"); got != want {
		t.Fatalf("SHOW IP mismatch:\n got %q\nwant %q", got, want)
	}
}

// TestShowUnknown: an unknown SHOW word answers the unknown command
// line.
func TestShowUnknown(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	if got := showBody(t, s, "SHOW BOGUS"); got != "UNKNOWN COMMAND\r\n" {
		t.Fatalf("an unknown SHOW word must answer UNKNOWN COMMAND, got %q", got)
	}
}
