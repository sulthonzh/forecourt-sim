// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The SET and CONFIGURE tests: every command writes the FSC owned
// configuration only, answers one simulator worded line plus the
// prompt and refuses bad values the same way. The commands need the
// privileged prompt; the gate itself is pinned in the session tests.

// authoriseCall records one Authorise route call.
type authoriseCall struct {
	fp     string
	preset contract.Preset
	user   string
}

// newSetController builds the fixture controller with a recording
// authorise hook and its fresh ethernet session.
func newSetController(t *testing.T, calls *[]authoriseCall) (*Session, *Controller) {
	t.Helper()
	c, _ := newTestController(t)
	c.o.Authorise = func(fp string, p contract.Preset, u string) error {
		*calls = append(*calls, authoriseCall{fp: fp, preset: p, user: u})
		return nil
	}
	return c.newSession(), c
}

// privSession logs a session in to the privileged prompt.
func privSession(t *testing.T, s *Session) {
	t.Helper()
	if out := string(s.Feed("hello")); !strings.HasSuffix(out, "l>") {
		t.Fatalf("remote login must reach l>, got %q", out)
	}
	if out := string(s.Feed("HELLO")); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("HELLO must ask for the password, got %q", out)
	}
	if out := string(s.Feed("hello")); !strings.HasSuffix(out, "L>") {
		t.Fatalf("the main password must reach L>, got %q", out)
	}
}

// TestSetTank: SET TANK writes the documented dialogue fields (fuel
// type code, quantity, low level) into the controller tank table and
// SHOW TANK reads them back; the core stock is untouched; unknown
// tanks and bad values are refused.
func TestSetTank(t *testing.T) {
	calls := &[]authoriseCall{}
	s, c := newSetController(t, calls)
	privSession(t, s)
	if got := showBody(t, s, "SET TANK 1 1 12345 5000"); got != "TANK 1 CONFIGURED\r\n" {
		t.Fatalf("SET TANK must confirm, got %q", got)
	}
	want := "TANK #1 DIESEL QUANTITY: 12.3 CAPACITY: 20000.0 LOW LEVEL: 5.0\r\n"
	if got := showBody(t, s, "SH TANK"); got != want {
		t.Fatalf("SH TANK must read the written row:\n got %q\nwant %q", got, want)
	}
	if got := c.core.Stock("T1"); got != 20000000 {
		t.Fatalf("SET TANK must never write the core stock, got %d", got)
	}
	if row := c.tanks[1]; row.fuelType != 1 || row.quantity != 12345 || row.low != 5000 {
		t.Fatalf("the tank row must carry the written values: %+v", row)
	}
	if got := showBody(t, s, "SET TANK 9 1 1 1"); got != "TANK 9 NOT CONFIGURED\r\n" {
		t.Fatalf("an unknown tank must be refused, got %q", got)
	}
	for _, bad := range []string{
		"SET TANK 1 1 1", "SET TANK 1 x 1 1", "SET TANK 1 1 -5 1",
		"SET TANK 1 99 1 1", "SET TANK 1 0 1 1",
	} {
		if got := showBody(t, s, bad); got != "INVALID VALUES\r\n" {
			t.Fatalf("%q must be refused, got %q", bad, got)
		}
	}
}

// TestSetPumpOn: SET PUMP ON routes the fuelling point through the
// Authorise option with a volume preset equal to the position max
// fuel and the manager user, answers one line and refuses an
// unconfigured position; the manager sale carries termination Z.
func TestSetPumpOn(t *testing.T) {
	calls := &[]authoriseCall{}
	s, c := newSetController(t, calls)
	privSession(t, s)
	if got := showBody(t, s, "SET PUMP ON 1"); got != "PUMP 1 ON\r\n" {
		t.Fatalf("SET PUMP ON must confirm, got %q", got)
	}
	if len(*calls) != 1 {
		t.Fatalf("the authorise route must run once, got %d calls", len(*calls))
	}
	call := (*calls)[0]
	if call.fp != "FP1" || call.user != pumpOnUser {
		t.Fatalf("the route must carry FP1 and the manager user, got %+v", call)
	}
	if call.preset.Kind != "volume" || call.preset.VolumeML == nil || *call.preset.VolumeML != defaultMaxFuelL*1000 {
		t.Fatalf("the preset must be the position max fuel volume, got %+v", call.preset)
	}
	if got := showBody(t, s, "SET PUMP ON 9"); got != "PUMP 9 NOT CONFIGURED\r\n" {
		t.Fatalf("an unknown pump must be refused, got %q", got)
	}
	if got := showBody(t, s, "SET PUMP ON x"); got != "INVALID VALUES\r\n" {
		t.Fatalf("a bad pump number must be refused, got %q", got)
	}

	// The manager pump-on sale carries termination Z.
	c.Observe(txnEnvelope(7))
	mgr := testTxn(9)
	mgr.UserID = pumpOnUser
	raw, err := json.Marshal(mgr)
	if err != nil {
		t.Fatal(err)
	}
	c.Observe(contract.Envelope{V: 1, Type: "event.transaction", Data: raw})
	if got := showBody(t, s, "SHOW TRANSACTIONS"); !strings.Contains(got, "TERMINATION Z") {
		t.Fatalf("the manager sale must list termination Z, got %q", got)
	}
	if got := showBody(t, s, "SHOW TRANSACTION 9"); !strings.Contains(got, "REASON FOR TERMINATION: MANAGER") {
		t.Fatalf("the manager sale must show the manager reason, got %q", got)
	}
}

// TestSetNetworkAndHost: SET NETWORK and its SET HOST alias write the
// primary host address and port; SHOW NETWORK reads them back; the
// timeout and max quantity keep their documented defaults; bad values
// are refused.
func TestSetNetworkAndHost(t *testing.T) {
	calls := &[]authoriseCall{}
	s, _ := newSetController(t, calls)
	privSession(t, s)
	if got := showBody(t, s, "SET NETWORK 10.1.2.3 4000"); got != "NETWORK CONFIGURED\r\n" {
		t.Fatalf("SET NETWORK must confirm, got %q", got)
	}
	want := "PRIMARY HOST IP ADDRESS: 10.1.2.3\r\n" +
		"PRIMARY HOST PORT: 4000\r\n" +
		"HOST AUTHORIZATION TIMEOUT (SECS): 15\r\n" +
		"MAX QUANTITY IF HOST DOWN AUTHS ALLOWED: 500\r\n" +
		"SEND TRANSACTIONS TO HOST: NO\r\n"
	if got := showBody(t, s, "SHOW NETWORK"); got != want {
		t.Fatalf("SHOW NETWORK must read the written host:\n got %q\nwant %q", got, want)
	}
	if got := showBody(t, s, "SET HOST 10.0.0.9 81"); got != "NETWORK CONFIGURED\r\n" {
		t.Fatalf("SET HOST must behave like SET NETWORK, got %q", got)
	}
	if got := showBody(t, s, "SHOW NETWORK"); !strings.Contains(got, "PRIMARY HOST IP ADDRESS: 10.0.0.9\r\n") ||
		!strings.Contains(got, "PRIMARY HOST PORT: 81\r\n") {
		t.Fatalf("the alias must write the same config, got %q", got)
	}
	for _, bad := range []string{
		"SET NETWORK", "SET NETWORK 10.1.2.3", "SET NETWORK 10.1.2.3 x",
		"SET NETWORK 10.1.2.3 0", "SET NETWORK 10.1.2.3 70000", "SET NETWORK bogus 80",
	} {
		if got := showBody(t, s, bad); got != "INVALID VALUES\r\n" {
			t.Fatalf("%q must be refused, got %q", bad, got)
		}
	}
}

// TestSetIP: bare SET IP restores the documented DHCP default with
// port 10001, SET IP with an address and a port disables DHCP; SHOW
// IP reads both back.
func TestSetIP(t *testing.T) {
	calls := &[]authoriseCall{}
	s, _ := newSetController(t, calls)
	privSession(t, s)
	if got := showBody(t, s, "SET IP 192.168.1.6 7777"); got != "DHCP DISABLED\r\nCA IP STATIC ADDRESS: 192.168.1.6\r\nCA IP PORT: 7777\r\n" {
		t.Fatalf("the static form must confirm like the documented response, got %q", got)
	}
	if got := showBody(t, s, "SHOW IP"); got != "DHCP: OFF\r\nCA IP STATIC ADDRESS: 192.168.1.6\r\nCA IP PORT: 7777\r\n" {
		t.Fatalf("SHOW IP must read the static config, got %q", got)
	}
	if got := showBody(t, s, "SET IP"); got != "DHCP ENABLED\r\nCA IP PORT: 10001\r\n" {
		t.Fatalf("the bare form must restore the DHCP default, got %q", got)
	}
	if got := showBody(t, s, "SHOW IP"); got != "DHCP: ON\r\nCA IP PORT: 10001\r\n" {
		t.Fatalf("SHOW IP must read the DHCP default, got %q", got)
	}
	for _, bad := range []string{
		"SET IP x", "SET IP 192.168.1.6 y", "SET IP 192.168.1.6",
		"SET IP 192.168.1.6 70000", "SET IP 300.1.1.1 7777",
	} {
		if got := showBody(t, s, bad); got != "INVALID VALUES\r\n" {
			t.Fatalf("%q must be refused, got %q", bad, got)
		}
	}
}

// TestSetPassword: SET PASSWORD rewrites the main gate and, with a
// second value, the remote gate; the new values gate fresh sessions
// and stay case sensitive.
func TestSetPassword(t *testing.T) {
	calls := &[]authoriseCall{}
	s, c := newSetController(t, calls)
	privSession(t, s)
	if got := showBody(t, s, "SET PASSWORD NEWMAIN NEWREMOTE"); got != "PASSWORDS CHANGED\r\n" {
		t.Fatalf("SET PASSWORD must confirm, got %q", got)
	}
	if c.o.MainPassword != "NEWMAIN" || c.o.RemotePassword != "NEWREMOTE" {
		t.Fatalf("the gates must carry the written passwords, got %q and %q", c.o.MainPassword, c.o.RemotePassword)
	}
	fresh := c.newSession()
	if out := string(fresh.Feed("hello")); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("the old remote password must stop working, got %q", out)
	}
	if out := string(fresh.Feed("NEWREMOTE")); !strings.HasSuffix(out, "l>") {
		t.Fatalf("the new remote password must open the gate, got %q", out)
	}
	fresh.Feed("HELLO")
	if out := string(fresh.Feed("newmain")); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("the comparison is case sensitive, got %q", out)
	}
	if out := string(fresh.Feed("NEWMAIN")); !strings.HasSuffix(out, "L>") {
		t.Fatalf("the new main password must open the privileged gate, got %q", out)
	}
	if got := showBody(t, s, "SET PASSWORD ONLYMAIN"); got != "PASSWORDS CHANGED\r\n" {
		t.Fatalf("the single value form must confirm, got %q", got)
	}
	if c.o.MainPassword != "ONLYMAIN" || c.o.RemotePassword != "NEWREMOTE" {
		t.Fatalf("the single form must change the main gate only, got %q and %q", c.o.MainPassword, c.o.RemotePassword)
	}
	if got := showBody(t, s, "SET PASSWORD"); got != "INVALID VALUES\r\n" {
		t.Fatalf("the empty form must be refused, got %q", got)
	}
}

// TestSetPasswordKeepsCase: the password values keep the case of the
// typed line (the command word is case insensitive, the values are
// not) and the rewritten gates compare case sensitively.
func TestSetPasswordKeepsCase(t *testing.T) {
	calls := &[]authoriseCall{}
	s, c := newSetController(t, calls)
	privSession(t, s)
	if got := showBody(t, s, "SET PASSWORD Abc123 Xyz789"); got != "PASSWORDS CHANGED\r\n" {
		t.Fatalf("SET PASSWORD must confirm, got %q", got)
	}
	if c.o.MainPassword != "Abc123" || c.o.RemotePassword != "Xyz789" {
		t.Fatalf("the gates must keep the typed case, got %q and %q", c.o.MainPassword, c.o.RemotePassword)
	}
	fresh := c.newSession()
	if out := string(fresh.Feed("xyz789")); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("the remote gate must stay case sensitive, got %q", out)
	}
	if out := string(fresh.Feed("Xyz789")); !strings.HasSuffix(out, "l>") {
		t.Fatalf("the mixed case remote password must open the gate, got %q", out)
	}
	fresh.Feed("HELLO")
	if out := string(fresh.Feed("abc123")); !strings.HasSuffix(out, "Password: ") {
		t.Fatalf("the main gate must stay case sensitive, got %q", out)
	}
	if out := string(fresh.Feed("Abc123")); !strings.HasSuffix(out, "L>") {
		t.Fatalf("the mixed case main password must open the gate, got %q", out)
	}
}

// TestConfigurePct: CONFIGURE PCT 1 POS n writes the position max
// fuel the SET PUMP ON preset carries and SHOW PUMP reads back; the
// position fuel type and tank stay core owned; bad values are
// refused.
func TestConfigurePct(t *testing.T) {
	calls := &[]authoriseCall{}
	s, _ := newSetController(t, calls)
	privSession(t, s)
	if got := showBody(t, s, "CONFIGURE PCT 1 POS 1 25"); got != "PCT 1 POSITION 1 CONFIGURED\r\n" {
		t.Fatalf("CONFIGURE PCT must confirm, got %q", got)
	}
	if got := showBody(t, s, "SHOW PUMP 1"); !strings.Contains(got, "ABSOLUTE MAX QUANTITY: 25 LITRE\r\n") {
		t.Fatalf("SHOW PUMP must read the configured max fuel, got %q", got)
	}
	showBody(t, s, "SET PUMP ON 1")
	if len(*calls) != 1 {
		t.Fatalf("the authorise route must run once, got %d calls", len(*calls))
	}
	preset := (*calls)[0].preset
	if preset.VolumeML == nil || *preset.VolumeML != 25000 {
		t.Fatalf("the preset must carry the configured max fuel volume, got %+v", preset)
	}
	for _, bad := range []string{
		"CONFIGURE PCT 2 POS 1 25", "CONFIGURE PCT 1 POS 9 25",
		"CONFIGURE PCT 1 POS 1", "CONFIGURE PCT 1 POS 1 x", "CONFIGURE PCT 1 POS 1 0",
	} {
		if got := showBody(t, s, bad); got != "INVALID VALUES\r\n" {
			t.Fatalf("%q must be refused, got %q", bad, got)
		}
	}
}

// TestSetAtNormalPrompt: every SET and CONFIGURE word is refused at
// the normal prompt with the privileged line.
func TestSetAtNormalPrompt(t *testing.T) {
	calls := &[]authoriseCall{}
	s, _ := newSetController(t, calls)
	s.Feed("hello")
	for _, line := range []string{"SET TANK 1 1 1 1", "SET PUMP ON 1", "SET IP", "CONFIGURE PCT 1 POS 1 10"} {
		if got := showBody(t, s, line); got != "PRIVILEGED ACCESS REQUIRED\r\n" {
			t.Fatalf("%q at the normal prompt must be refused, got %q", line, got)
		}
	}
}
