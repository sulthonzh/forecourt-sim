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

func TestEveryDefaultAddressBindsLoopback(t *testing.T) {
	var l listenFlags
	fs := stationFlagSet(&l)
	for _, name := range []string{"fcc-addr", "dispenser-addr", "payment-addr", "printer-addr", "control-addr"} {
		got := fs.Lookup(name).DefValue
		if !strings.HasPrefix(got, "127.0.0.1:") {
			t.Fatalf("%s default %q must bind the loopback interface", name, got)
		}
	}
	for name, c := range components {
		var cl listenFlags
		cfs := componentFlagSet(name, &cl)
		got := cfs.Lookup("addr").DefValue
		if got != c.devAddr || !strings.HasPrefix(got, "127.0.0.1:") {
			t.Fatalf("%s default %q must be its loopback address %s", name, got, c.devAddr)
		}
	}
	var rl listenFlags
	_ = rl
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
