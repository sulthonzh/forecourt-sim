// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The session model tests: path prompts, the remote and main password
// gates, the six failure lockout, the ten idle minutes privilege drop,
// HELLO and BYE, the case rules and the echo.

var testEpoch = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

// fscDoc is the minimal station document behind the fsc tests.
func fscDoc() contract.StationDocument {
	return contract.StationDocument{
		StationID: "S1", Name: "TEST STATION", Currency: "IDR",
		Products: []contract.Product{
			{ID: "P1", Name: "DIESEL", UnitPriceMinor: 10000},
		},
		Tanks: []contract.Tank{
			{ID: "T1", ProductID: "P1", CapacityML: 20000000, OpeningStockML: 20000000},
		},
		FuellingPoints: []contract.FuellingPoint{
			{ID: "FP1", Label: "PUMP 1", Nozzles: []contract.Nozzle{{ID: "FP1.1", ProductID: "P1"}}},
		},
	}
}

// newTestSession builds a session on the fixture controller with the
// echo on and the ethernet path.
func newTestSession(t *testing.T) (*Session, *Controller, *clock.Clock) {
	t.Helper()
	c, clk := newTestController(t)
	return c.newSession(), c, clk
}

// TestSessionRemoteGateAndPrompt: the correct remote password answers
// the ethernet prompt.
func TestSessionRemoteGateAndPrompt(t *testing.T) {
	s, _, _ := newTestSession(t)
	out := string(s.Feed("hello"))
	if out != "hello\r\nl>" {
		t.Fatalf("the remote login must answer the echo and the l> prompt, got %q", out)
	}
}

// TestSessionWrongPasswordReprompts: a wrong password counts one
// failure and asks again.
func TestSessionWrongPasswordReprompts(t *testing.T) {
	s, _, _ := newTestSession(t)
	out := string(s.Feed("nope"))
	if out != "nope\r\nPassword: " {
		t.Fatalf("a wrong password must re-prompt, got %q", out)
	}
	if out2 := string(s.Feed("hello")); out2 != "hello\r\nl>" {
		t.Fatalf("the gate must still accept the right password, got %q", out2)
	}
}

// TestSessionPasswordsCaseSensitive: the gates compare case
// sensitively, so HELLO does not open the remote gate.
func TestSessionPasswordsCaseSensitive(t *testing.T) {
	s, _, _ := newTestSession(t)
	if out := string(s.Feed("HELLO")); out != "HELLO\r\nPassword: " {
		t.Fatalf("HELLO must fail the case sensitive remote gate, got %q", out)
	}
	if out := string(s.Feed("hello")); out != "hello\r\nl>" {
		t.Fatalf("the right password must still work after a case failure, got %q", out)
	}
}

// TestSessionLockoutAfterSixBad: six consecutive failures suspend the
// login for thirty virtual minutes; the correct password during the
// suspension is refused, and the gate reopens when the clock passes it.
func TestSessionLockoutAfterSixBad(t *testing.T) {
	s, _, clk := newTestSession(t)
	for i := 0; i < 5; i++ {
		if out := string(s.Feed("nope")); !strings.HasSuffix(out, "Password: ") {
			t.Fatalf("failure %d must re-prompt, got %q", i+1, out)
		}
	}
	out := string(s.Feed("nope"))
	if !strings.Contains(out, "LOGIN SUSPENDED FOR 30 MINUTES") {
		t.Fatalf("the sixth failure must suspend the login, got %q", out)
	}
	if out := string(s.Feed("hello")); !strings.Contains(out, "LOGIN SUSPENDED FOR 30 MINUTES") {
		t.Fatalf("the suspension must refuse the correct password, got %q", out)
	}
	if err := clk.Advance(29 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if out := string(s.Feed("hello")); !strings.Contains(out, "LOGIN SUSPENDED FOR 30 MINUTES") {
		t.Fatalf("the suspension must hold until the full thirty minutes, got %q", out)
	}
	if err := clk.Advance(1 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if out := string(s.Feed("hello")); out != "hello\r\nl>" {
		t.Fatalf("after thirty minutes the gate must reopen, got %q", out)
	}
}

// TestSessionLockoutSurvivesReconnect: the suspension is device
// wide, the guide's lockout of the port: a fresh connection meets the
// suspension a previous connection triggered until the virtual clock
// passes it.
func TestSessionLockoutSurvivesReconnect(t *testing.T) {
	s, c, clk := newTestSession(t)
	for i := 0; i < lockoutFailures; i++ {
		if out := string(s.Feed("nope")); !strings.Contains(out, "Password: ") && !strings.Contains(out, "LOGIN SUSPENDED") {
			t.Fatalf("failure %d must ask again, got %q", i+1, out)
		}
	}
	if out := string(s.Feed("nope")); !strings.Contains(out, "LOGIN SUSPENDED FOR 30 MINUTES") {
		t.Fatalf("the sixth failure must suspend the login, got %q", out)
	}
	reconnect := c.newSession()
	if out := string(reconnect.Feed("hello")); !strings.Contains(out, "LOGIN SUSPENDED FOR 30 MINUTES") {
		t.Fatalf("a reconnect must meet the device wide suspension, got %q", out)
	}
	if err := clk.Advance(30 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if out := string(reconnect.Feed("hello")); out != "hello\r\nl>" {
		t.Fatalf("after thirty minutes the reconnect must log in, got %q", out)
	}
}

// TestSessionHelloGate: HELLO starts the main password gate and the
// main password lifts the session to the privileged prompt.
func TestSessionHelloGate(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	out := string(s.Feed("HELLO"))
	if out != "HELLO\r\nPassword: " {
		t.Fatalf("HELLO must start the main gate, got %q", out)
	}
	out = string(s.Feed("hello"))
	if out != "hello\r\nL>" {
		t.Fatalf("the main password must answer the L> prompt, got %q", out)
	}
}

// TestSessionPrivilegeRequired: a non SHOW command at the normal
// prompt answers one refusal line plus the prompt.
func TestSessionPrivilegeRequired(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	out := string(s.Feed("SET IP DHCP"))
	if out != "SET IP DHCP\r\nPRIVILEGED ACCESS REQUIRED\r\nl>" {
		t.Fatalf("a privileged command must be refused at l>, got %q", out)
	}
}

// TestSessionUnknownCommand: an unknown command answers one
// simulator worded line plus the prompt. The word reaches the command
// dispatcher only at the privileged prompt (every non SHOW word at
// the normal prompt is refused as privileged).
func TestSessionUnknownCommand(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	s.Feed("HELLO")
	s.Feed("hello")
	if out := string(s.Feed("BOGUS")); out != "BOGUS\r\nUNKNOWN COMMAND\r\nL>" {
		t.Fatalf("an unknown command must answer UNKNOWN COMMAND, got %q", out)
	}
}

// TestSessionIdleDropsPrivilege: ten idle virtual minutes drop the
// privileged session back to the normal prompt. An empty line is a
// bare CRLF from the terminal: the echo mirrors it before the prompt.
func TestSessionIdleDropsPrivilege(t *testing.T) {
	s, _, clk := newTestSession(t)
	s.Feed("hello")
	s.Feed("HELLO")
	s.Feed("hello")
	if out := string(s.Feed("")); out != "\r\nL>" {
		t.Fatalf("the idle session must still be privileged, got %q", out)
	}
	if err := clk.Advance(10 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if out := string(s.Feed("")); out != "\r\nl>" {
		t.Fatalf("ten idle minutes must drop the privilege, got %q", out)
	}
}

// TestSessionIdleInsideLimitKeepsPrivilege: nine idle minutes do not.
func TestSessionIdleInsideLimitKeepsPrivilege(t *testing.T) {
	s, _, clk := newTestSession(t)
	s.Feed("hello")
	s.Feed("HELLO")
	s.Feed("hello")
	if err := clk.Advance(9 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if out := string(s.Feed("")); out != "\r\nL>" {
		t.Fatalf("nine idle minutes must keep the privilege, got %q", out)
	}
}

// TestSessionCFPacing: the session carries the computer format stream
// on the privileged state: the command answer opens with the header
// and the first record, every computer CRLF paces one record, the
// last CRLF closes the stream with // and the session returns to the
// prompt it streamed from.
func TestSessionCFPacing(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	s.Feed("HELLO")
	s.Feed("hello")
	out := string(s.startCF(newCFStream(cfHeader(), []string{"REC1\r\n", "REC2\r\n"})))
	if out != cfHeader()+"REC1\r\n" {
		t.Fatalf("the stream must open with the header and the first record, got %q", out)
	}
	if s.state != stateCF {
		t.Fatalf("the session must sit in the stream state, got %v", s.state)
	}
	if out := string(s.Feed("")); out != "REC2\r\n" {
		t.Fatalf("one computer CRLF must pace one record, got %q", out)
	}
	if out := string(s.Feed("")); out != "//\r\n" {
		t.Fatalf("the last CRLF must close the stream with //, got %q", out)
	}
	if s.state != statePriv {
		t.Fatalf("the stream must return the session to the privileged state, got %v", s.state)
	}
	if out := string(s.Feed("")); out != "\r\nL>" {
		t.Fatalf("after the stream the prompt must return, got %q", out)
	}
}

// TestSessionCFAbort: the computer's X aborts the stream with the
// backslash line, the session returns to its prompt and a junk line
// inside a stream is ignored (nothing comes back for it).
func TestSessionCFAbort(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	s.Feed("HELLO")
	s.Feed("hello")
	s.startCF(newCFStream(cfHeader(), []string{"REC1\r\n", "REC2\r\n"}))
	if out := string(s.Feed("junk")); out != "" {
		t.Fatalf("a junk line inside the stream must be ignored, got %q", out)
	}
	if out := string(s.Feed("X")); out != "\\\r\n" {
		t.Fatalf("the X abort must answer the backslash line, got %q", out)
	}
	if s.state != statePriv {
		t.Fatalf("the abort must return the session to the privileged state, got %v", s.state)
	}
}

// TestSessionBye: BYE logs the session out.
func TestSessionBye(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.Feed("hello")
	out := string(s.Feed("BYE"))
	if out != "BYE\r\nLOGOUT\r\n" {
		t.Fatalf("BYE must log out, got %q", out)
	}
	if !s.closed {
		t.Fatal("BYE must close the session")
	}
	if out := string(s.Feed("hello")); out != "" {
		t.Fatalf("a closed session must stay silent, got %q", out)
	}
}

// TestSessionEchoOff: with the echo off the answers carry no echo of
// the typed line.
func TestSessionEchoOff(t *testing.T) {
	c, _ := newTestController(t)
	c.o.Echo = false
	s := c.newSession()
	if out := string(s.Feed("hello")); out != "l>" {
		t.Fatalf("the echo must be off, got %q", out)
	}
}

// TestSessionPromptsByPath pins the prompt of every connection path.
func TestSessionPromptsByPath(t *testing.T) {
	c, _ := newTestController(t)
	for path, want := range map[string][2]string{
		"ethernet": {"l>", "L>"},
		"modem":    {"r>", "R>"},
		"direct":   {">", "P>"},
	} {
		c.o.Path = path
		s := c.newSession()
		if got := string(s.greeting()); path != "direct" && got != "Password: " {
			t.Fatalf("%s: the remote gate must greet with the password prompt, got %q", path, got)
		}
		if path == "direct" {
			if got := string(s.Feed("")); got != "\r\n"+want[0] {
				t.Fatalf("%s: normal prompt = %q, want %q", path, got, want[0])
			}
			s.state = statePriv
			if got := s.prompt(); got != want[1] {
				t.Fatalf("%s: privileged prompt = %q, want %q", path, got, want[1])
			}
			continue
		}
		s.Feed("hello")
		if got := string(s.Feed("")); got != "\r\n"+want[0] {
			t.Fatalf("%s: normal prompt = %q, want %q", path, got, want[0])
		}
		s.Feed("HELLO")
		s.Feed("hello")
		if got := string(s.Feed("")); got != "\r\n"+want[1] {
			t.Fatalf("%s: privileged prompt = %q, want %q", path, got, want[1])
		}
	}
}
