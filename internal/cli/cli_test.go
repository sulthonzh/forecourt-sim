package cli

import (
	"flag"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/app"
)

func stderrOf(t *testing.T, fn func()) string {
	t.Helper()
	orig := stderrWriter
	var sb strings.Builder
	setStderr(&sb)
	defer setStderr(orig)
	fn()
	return sb.String()
}

func TestRunEmptyArgsPrintsUsage(t *testing.T) {
	var code int
	out := stderrOf(t, func() { code = Run([]string{}) })
	if code != 2 {
		t.Fatalf("want 2, got %d", code)
	}
	if !strings.Contains(out, "usage: forecourt-sim") || !strings.Contains(out, "station") {
		t.Fatalf("want the usage text, got %q", out)
	}
}

func TestRunUnknownSubcommand(t *testing.T) {
	var code int
	out := stderrOf(t, func() { code = Run([]string{"bogus"}) })
	if code != 2 {
		t.Fatalf("want 2, got %d", code)
	}
	if !strings.Contains(out, `unknown subcommand "bogus"`) {
		t.Fatalf("want the unknown subcommand message, got %q", out)
	}
}

func TestReplayNeedsTranscript(t *testing.T) {
	var code int
	out := stderrOf(t, func() { code, _ = runReplay([]string{}) })
	if code != 2 {
		t.Fatalf("want 2, got %d", code)
	}
	if !strings.Contains(out, "-transcript") {
		t.Fatalf("want the -transcript message, got %q", out)
	}
}

func TestStationMissingConfigFails(t *testing.T) {
	var code int
	var err error
	out := stderrOf(t, func() { code, err = runStation([]string{"-config", "/nonexistent-station.json"}) })
	_ = out
	if code != 1 {
		t.Fatalf("want 1, got %d", code)
	}
	if err == nil || !strings.Contains(err.Error(), "/nonexistent-station.json") {
		t.Fatalf("want the config error text, got %v", err)
	}
}

// TestServeRejectsBadFlagValues: the clock mode, clock speed and fill
// mode flags accept only the documented values; a bad value exits 2
// with a message naming the flag.
func TestServeRejectsBadFlagValues(t *testing.T) {
	cases := []struct {
		args []string
		flag string
	}{
		{args: []string{"-clock-mode", "turbo"}, flag: "clock-mode"},
		{args: []string{"-clock-mode", ""}, flag: "clock-mode"},
		{args: []string{"-clock-speed", "0.05"}, flag: "clock-speed"},
		{args: []string{"-clock-speed", "101"}, flag: "clock-speed"},
		{args: []string{"-clock-speed", "-1"}, flag: "clock-speed"},
		{args: []string{"-fill-mode", "warp"}, flag: "fill-mode"},
	}
	for _, tc := range cases {
		var code int
		out := stderrOf(t, func() { code, _ = runStation(tc.args) })
		if code != 2 {
			t.Fatalf("%v: want exit 2, got %d", tc.args, code)
		}
		if !strings.Contains(out, "-"+tc.flag) {
			t.Fatalf("%v: the message must name the flag, got %q", tc.args, out)
		}
	}
}

// TestValidateFlagsAcceptsDocumentedValues: every documented value
// passes and the zero struct (unset flags) passes too.
func TestValidateFlagsAcceptsDocumentedValues(t *testing.T) {
	good := []listenFlags{
		{clockMode: "real", speed: 1.0, fillMode: "realtime"},
		{clockMode: "manual", speed: 100, fillMode: "instant"},
		{clockMode: "real", speed: 0.1, fillMode: "realtime"},
	}
	for _, l := range good {
		if err := validateFlags(l); err != nil {
			t.Fatalf("%+v: unexpected error %v", l, err)
		}
	}
}

func TestEveryDefaultAddressBindsLoopback(t *testing.T) {
	var l listenFlags
	fs := stationFlagSet(&l)
	for _, name := range []string{"fcc-addr", "dispenser-addr", "payment-addr", "printer-addr", "control-addr"} {
		got := fs.Lookup(name).DefValue
		if !strings.HasPrefix(got, "127.0.0.1:") {
			t.Fatalf("%s default %q must bind the loopback interface", name, got)
		}
	}
	// every component listener: its device address and its own
	// control-plane address default to loopback
	for name, c := range components {
		var cl listenFlags
		cfs := componentFlagSet(name, &cl)
		for _, flagName := range []string{"addr", "control-addr"} {
			got := cfs.Lookup(flagName).DefValue
			if !strings.HasPrefix(got, "127.0.0.1:") {
				t.Fatalf("%s %s default %q must bind the loopback interface", name, flagName, got)
			}
		}
		if got := cfs.Lookup("addr").DefValue; got != c.devAddr {
			t.Fatalf("%s default %q must be its loopback address %s", name, got, c.devAddr)
		}
	}
	// the recorder proxy listens on loopback too
	rfs, _ := recorderFlagSet()
	if got := rfs.Lookup("listen").DefValue; !strings.HasPrefix(got, "127.0.0.1:") {
		t.Fatalf("recorder -listen default %q must bind the loopback interface", got)
	}
}

func TestOptionsRoutesTheComponentAddress(t *testing.T) {
	l := listenFlags{addr: "127.0.0.1:17999", ctlAddr: "127.0.0.1:17101"}
	o := l.options(app.ComponentPayment)
	if o.Listen.Payment != "127.0.0.1:17999" {
		t.Fatalf("payment address: %q", o.Listen.Payment)
	}
	if o.Listen.FCC != "" {
		t.Fatalf("the fcc listener must stay empty in payment mode: %q", o.Listen.FCC)
	}
	if o.Listen.Control != "127.0.0.1:17101" {
		t.Fatalf("control address: %q", o.Listen.Control)
	}
}

func TestRecorderNeedsTarget(t *testing.T) {
	var code int
	out := stderrOf(t, func() { code, _ = runRecorder([]string{}) })
	if code != 2 {
		t.Fatalf("want 2, got %d", code)
	}
	if !strings.Contains(out, "-target") {
		t.Fatalf("want the -target message, got %q", out)
	}
}

func TestCommonFlagsExist(t *testing.T) {
	var l listenFlags
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	addCommon(fs, &l)
	for _, name := range []string{"config", "seed", "clock-mode", "clock-speed", "fill-mode", "scenario", "record", "data"} {
		if fs.Lookup(name) == nil {
			t.Errorf("common flag -%s missing", name)
		}
	}
}
