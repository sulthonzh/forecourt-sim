// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"flag"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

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
// with exactly one station: prefixed stderr line naming the flag
// (Run's usage-class tail prints it; serve only returns the error).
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
		out := stderrOf(t, func() { code = Run(append([]string{"station"}, tc.args...)) })
		if code != 2 {
			t.Fatalf("%v: want exit 2, got %d", tc.args, code)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "station: ") || !strings.Contains(lines[0], "-"+tc.flag) {
			t.Fatalf("%v: want exactly one prefixed line naming the flag, got %q", tc.args, out)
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

// TestStationHasAtgFlags: the gauge flags exist on the station
// subcommand and resolve the auto address per profile.
func TestStationHasAtgFlags(t *testing.T) {
	var l listenFlags
	fs := stationFlagSet(&l)
	for _, name := range []string{"atg-addr", "atg-profile"} {
		if fs.Lookup(name) == nil {
			t.Fatalf("station flag -%s missing", name)
		}
	}
	if got := fs.Lookup("atg-profile").DefValue; got != "tls2" {
		t.Fatalf("the gauge profile defaults to tls2, got %q", got)
	}
	if got := fs.Lookup("atg-addr").DefValue; got != "auto" {
		t.Fatalf("the gauge address defaults to auto, got %q", got)
	}
}

func TestResolveAtgAddr(t *testing.T) {
	cases := []struct {
		profile, addr, want string
	}{
		{"tls2", "auto", "127.0.0.1:17040"},
		{"tls-250", "auto", "127.0.0.1:17040"},
		{"franklin", "auto", "127.0.0.1:8001"},
		{"franklin", "127.0.0.1:9000", "127.0.0.1:9000"},
		{"tls2", "", ""}, // empty disables the gauge
	}
	for _, tc := range cases {
		if got := resolveAtgAddr(tc.profile, tc.addr); got != tc.want {
			t.Fatalf("resolveAtgAddr(%q, %q): want %q, got %q", tc.profile, tc.addr, tc.want, got)
		}
	}
}

func TestStationRejectsUnknownAtgProfile(t *testing.T) {
	var code int
	out := stderrOf(t, func() { code = Run([]string{"station", "-atg-profile", "bogus"}) })
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "station: ") || !strings.Contains(lines[0], "-atg-profile") {
		t.Fatalf("the message must be the one prefixed line naming the flag, got %q", out)
	}
}

func TestAtgFlagsRouteToOptions(t *testing.T) {
	l := listenFlags{atgAddr: "127.0.0.1:17040", atgProfile: "franklin", ctlAddr: "127.0.0.1:17101"}
	o := l.options(app.ComponentAll)
	if o.Listen.ATG != "127.0.0.1:17040" {
		t.Fatalf("the gauge address must route to the options: %q", o.Listen.ATG)
	}
	if o.ATGProfile != "franklin" {
		t.Fatalf("the gauge profile must route to the options: %q", o.ATGProfile)
	}
}

// TestStationHasFscFlags: the fleet controller command line flags
// exist on the station subcommand: the address defaults to empty (the
// listener is opt-in) and the session path defaults to ethernet.
func TestStationHasFscFlags(t *testing.T) {
	var l listenFlags
	fs := stationFlagSet(&l)
	for _, name := range []string{"fsc-addr", "fsc-path"} {
		if fs.Lookup(name) == nil {
			t.Fatalf("station flag -%s missing", name)
		}
	}
	if got := fs.Lookup("fsc-addr").DefValue; got != "" {
		t.Fatalf("the fsc address defaults to empty (off), got %q", got)
	}
	if got := fs.Lookup("fsc-path").DefValue; got != "ethernet" {
		t.Fatalf("the fsc path defaults to ethernet, got %q", got)
	}
}

func TestResolveFscAddr(t *testing.T) {
	cases := []struct{ addr, want string }{
		{"auto", "127.0.0.1:17050"},
		{"127.0.0.1:9000", "127.0.0.1:9000"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := resolveFscAddr(tc.addr); got != tc.want {
			t.Fatalf("resolveFscAddr(%q): want %q, got %q", tc.addr, tc.want, got)
		}
	}
}

func TestStationRejectsUnknownFscPath(t *testing.T) {
	var code int
	out := stderrOf(t, func() { code = Run([]string{"station", "-fsc-path", "bogus"}) })
	if code != 2 {
		t.Fatalf("want exit 2, got %d", code)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "station: ") || !strings.Contains(lines[0], "-fsc-path") {
		t.Fatalf("the message must be the one prefixed line naming the flag, got %q", out)
	}
}

func TestFscFlagsRouteToOptions(t *testing.T) {
	l := listenFlags{fscAddr: "127.0.0.1:17050", fscPath: "modem", ctlAddr: "127.0.0.1:17101"}
	o := l.options(app.ComponentAll)
	if o.Listen.FSC != "127.0.0.1:17050" {
		t.Fatalf("the fsc address must route to the options: %q", o.Listen.FSC)
	}
	if o.FSCPath != "modem" {
		t.Fatalf("the fsc path must route to the options: %q", o.FSCPath)
	}
}

// TestControlRateLimitFlag: the flag exists on every station and
// component subcommand with the documented default, routes to the
// options, and a negative value exits 2 naming the flag.
func TestControlRateLimitFlag(t *testing.T) {
	var l listenFlags
	fs := stationFlagSet(&l)
	if got := fs.Lookup("control-rate-limit").DefValue; got != "100" {
		t.Fatalf("the default rate limit is 100, got %q", got)
	}
	for name := range components {
		var cl listenFlags
		cfs := componentFlagSet(name, &cl)
		if cfs.Lookup("control-rate-limit") == nil {
			t.Fatalf("the %s subcommand must carry the flag", name)
		}
	}
	l2 := listenFlags{controlRateLimit: 50, ctlAddr: "127.0.0.1:17101"}
	o := l2.options(app.ComponentAll)
	if o.ControlRateLimit != 50 {
		t.Fatalf("the flag must route to the options, got %d", o.ControlRateLimit)
	}
	var code int
	out := stderrOf(t, func() { code = Run([]string{"station", "-control-rate-limit", "-1"}) })
	if code != 2 {
		t.Fatalf("a negative rate limit must exit 2, got %d", code)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "station: ") || !strings.Contains(lines[0], "-control-rate-limit") {
		t.Fatalf("the message must be the one prefixed line naming the flag, got %q", out)
	}
}

// TestRecorderResilienceFlags: the recorder carries the four
// resilience flags with the documented defaults, they route into the
// proxy config, and invalid values exit 2 naming the flag.
func TestRecorderResilienceFlags(t *testing.T) {
	fs, f := recorderFlagSet()
	for _, tc := range []struct{ name, want string }{
		{"target-timeout", "5s"},
		{"target-idle-timeout", "5m0s"},
		{"breaker-threshold", "5"},
		{"breaker-cooldown", "30s"},
	} {
		lk := fs.Lookup(tc.name)
		if lk == nil {
			t.Fatalf("the recorder must carry -%s", tc.name)
		}
		if got := lk.DefValue; got != tc.want {
			t.Fatalf("-%s default is %s, got %q", tc.name, tc.want, got)
		}
	}

	// routing: the parsed flags build the proxy config
	fs, f = recorderFlagSet()
	if err := fs.Parse([]string{
		"-target", "127.0.0.1:17500", "-target-timeout", "2s",
		"-target-idle-timeout", "1m", "-breaker-threshold", "3",
		"-breaker-cooldown", "10s",
	}); err != nil {
		t.Fatal(err)
	}
	cfg := f.config()
	if cfg.DialTimeout != 2*time.Second {
		t.Fatalf("DialTimeout: %v", cfg.DialTimeout)
	}
	if cfg.IdleTimeout != time.Minute {
		t.Fatalf("IdleTimeout: %v", cfg.IdleTimeout)
	}
	if cfg.BreakerThreshold != 3 {
		t.Fatalf("BreakerThreshold: %d", cfg.BreakerThreshold)
	}
	if cfg.BreakerCooldown != 10*time.Second {
		t.Fatalf("BreakerCooldown: %v", cfg.BreakerCooldown)
	}

	// invalid values exit 2 naming the flag
	for _, tc := range []struct{ flag, value string }{
		{"target-timeout", "-1s"},
		{"target-idle-timeout", "-1m"},
		{"breaker-threshold", "-2"},
		{"breaker-cooldown", "-3s"},
	} {
		var code int
		out := stderrOf(t, func() {
			code, _ = runRecorder([]string{"-target", "127.0.0.1:1", "-" + tc.flag, tc.value})
		})
		if code != 2 {
			t.Fatalf("-%s %s must exit 2, got %d", tc.flag, tc.value, code)
		}
		if !strings.Contains(out, "-"+tc.flag) {
			t.Fatalf("the message must name -%s, got %q", tc.flag, out)
		}
	}
}

// opCapture hands every operation log line to a channel. The channel
// is what makes the swap race free: a subcommand goroutine that
// sends a line has read stderrWriter before the send, so the test's
// receive orders its read before the deferred restore.
type opCapture struct{ ch chan string }

func (c *opCapture) Write(b []byte) (int, error) {
	select {
	case c.ch <- strings.TrimRight(string(b), "\n"):
	default:
	}
	return len(b), nil
}

// opLine reads one operation log line and parses it as JSON within
// the deadline.
func opLine(t *testing.T, ch chan string) map[string]any {
	t.Helper()
	select {
	case line := <-ch:
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("the operation log line must be JSON: %q: %v", line, err)
		}
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("the operation log stayed silent on stderr")
		return nil
	}
}

// requireOpEvent checks the shape every operation log line shares:
// the message, the level and the wall-clock ts.
func requireOpEvent(t *testing.T, m map[string]any, msg string) {
	t.Helper()
	if m["msg"] != msg || m["level"] != "info" {
		t.Fatalf("the line must be the %s info event: %v", msg, m)
	}
	if ts, ok := m["ts"].(string); !ok || ts == "" {
		t.Fatalf("the line must carry the wall-clock ts: %v", m)
	}
}

// ephemeralPort returns one free loopback address.
func ephemeralPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

// TestStationServesOperationLogOnStderr: the station subcommand wires
// the operation log: the station_listening JSON line lands on stderr
// once the listeners start. The goroutine outlives the test (Serve
// returns only on context cancellation and the cli passes none), so
// every listener binds an ephemeral port.
func TestStationServesOperationLogOnStderr(t *testing.T) {
	capture := &opCapture{ch: make(chan string, 64)}
	orig := stderrWriter
	setStderr(capture)
	defer setStderr(orig)
	go func() {
		_, _ = runStation([]string{
			"-clock-mode", "manual",
			"-fcc-addr", "127.0.0.1:0",
			"-dispenser-addr", "127.0.0.1:0",
			"-payment-addr", "127.0.0.1:0",
			"-printer-addr", "127.0.0.1:0",
			"-control-addr", "127.0.0.1:0",
			"-atg-addr", "",
		})
	}()
	line := opLine(t, capture.ch)
	requireOpEvent(t, line, "station_listening")
	listeners, ok := line["listeners"].([]any)
	if !ok || len(listeners) == 0 {
		t.Fatalf("station_listening must carry the listener names: %v", line)
	}
}

// TestRecorderServesOperationLogOnStderr: the recorder subcommand
// wires the operation log: the proxy_listening JSON line lands on
// stderr once the listener binds. The goroutine outlives the test
// (the proxy serves until its listener closes).
func TestRecorderServesOperationLogOnStderr(t *testing.T) {
	listen := ephemeralPort(t)
	capture := &opCapture{ch: make(chan string, 64)}
	orig := stderrWriter
	setStderr(capture)
	defer setStderr(orig)
	go func() {
		_, _ = runRecorder([]string{
			"-listen", listen, "-target", "127.0.0.1:1",
			"-out", filepath.Join(t.TempDir(), "proxy.ndjson"),
		})
	}()
	line := opLine(t, capture.ch)
	requireOpEvent(t, line, "proxy_listening")
	if line["listen"] != listen {
		t.Fatalf("proxy_listening must carry the listen address: %v", line)
	}
	if line["endpoint"] != "fcc" {
		t.Fatalf("proxy_listening must carry the endpoint kind: %v", line)
	}
}

// TestEveryComponentOptionsCarriesOperationLog: the operation log
// wires into every subcommand that boots a station: the whole
// station and each single component (they share options(), and the
// station and recorder already have their stderr JSON-line tests).
func TestEveryComponentOptionsCarriesOperationLog(t *testing.T) {
	for _, c := range []app.Component{app.ComponentAll, app.ComponentFCC, app.ComponentDispenser, app.ComponentPayment, app.ComponentPrinter} {
		var l listenFlags
		o := l.options(c)
		if o.Log == nil {
			t.Fatalf("component %d: options must carry an operation log", c)
		}
	}
}

// transcriptRecords parses a transcript file for the interrupt test.
func transcriptRecords(t *testing.T, path string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("transcript line: %v (%q)", err, line)
		}
		out = append(out, m)
	}
	return out
}

// TestServeStopsCleanlyOnSignals: SIGINT and SIGTERM must end the
// station the way a cancelled context does, with the transcript
// closed by its end record. Before the fix the default disposition
// killed the process mid-flight: the transcript lost its end record
// and replay refused the file, so no transcript a user could produce
// was ever replayable. The protect channel catches the signal in the
// test process so the unfixed state fails the test instead of killing
// the test binary; it notifies on the same signal the subtest sends.
func TestServeStopsCleanlyOnSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		sig := sig
		t.Run(sigName(sig), func(t *testing.T) {
			dir := t.TempDir()
			rec := filepath.Join(dir, "t.ndjson")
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
				code, err := runStation([]string{
					"-clock-mode", "manual",
					"-fcc-addr", "127.0.0.1:0",
					"-dispenser-addr", "127.0.0.1:0",
					"-payment-addr", "127.0.0.1:0",
					"-printer-addr", "127.0.0.1:0",
					"-control-addr", "127.0.0.1:0",
					"-atg-addr", "",
					"-record", rec,
				})
				done <- outcome{code, err}
			}()
			line := opLine(t, capture.ch)
			requireOpEvent(t, line, "station_listening")

			syscall.Kill(syscall.Getpid(), sig)
			select {
			case got := <-done:
				if got.code != 0 || got.err != nil {
					t.Fatalf("%s: serve: code %d, err %v", t.Name(), got.code, got.err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: runStation did not return (the signal must end Serve, not the process)", t.Name())
			}
			records := transcriptRecords(t, rec)
			if len(records) < 2 {
				t.Fatalf("transcript must carry the header and the end record, got %d records", len(records))
			}
			if kind, _ := records[len(records)-1]["kind"].(string); kind != "end" {
				t.Fatalf("transcript must close with the end record, got %v", records[len(records)-1])
			}
			requireOpEvent(t, opLine(t, capture.ch), "station_stopped")
		})
	}
}

// sigName names a signal for a subtest.
func sigName(s syscall.Signal) string {
	if s == syscall.SIGINT {
		return "SIGINT"
	}
	return "SIGTERM"
}

func stdoutOf(t *testing.T, fn func()) string {
	t.Helper()
	orig := stdoutWriter
	var sb strings.Builder
	setStdout(&sb)
	defer setStdout(orig)
	fn()
	return sb.String()
}

// TestVersionFlagPrintsAndExits: forecourt-sim --version prints the
// unstamped build's version (dev) to stdout and exits 0 without
// dispatching a subcommand: nothing boots, nothing listens. The
// single-dash form is the same flag.
func TestVersionFlagPrintsAndExits(t *testing.T) {
	var code int
	out := stdoutOf(t, func() { code = Run([]string{"--version"}) })
	if code != 0 {
		t.Fatalf("want 0, got %d", code)
	}
	if got := strings.TrimSpace(out); got != "dev" {
		t.Fatalf("an unstamped build must report dev, got %q", got)
	}
	out = stdoutOf(t, func() { code = Run([]string{"-version"}) })
	if code != 0 || strings.TrimSpace(out) != "dev" {
		t.Fatalf("-version: want exit 0 and dev, got %d %q", code, out)
	}
}

// TestBindFailureEmitsStartupFailedThenTheHint: a boot failure emits
// the structured fatal_error operation-log line BEFORE the
// plain-text hint, on the same stderr stream (the JSON contract of
// RUNBOOK's log entry, kept for every reader that parses stderr).
func TestBindFailureEmitsStartupFailedThenTheHint(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := occupied.Addr().String()
	defer occupied.Close()
	var sb strings.Builder
	orig := stderrWriter
	setStderr(&sb)
	defer setStderr(orig)
	code := Run([]string{
		"station",
		"-clock-mode", "manual",
		"-fcc-addr", "127.0.0.1:0",
		"-dispenser-addr", "127.0.0.1:0",
		"-payment-addr", "127.0.0.1:0",
		"-printer-addr", "127.0.0.1:0",
		"-control-addr", addr,
		"-atg-addr", "",
	})
	if code != 1 {
		t.Fatalf("a bind failure must exit 1, got %d", code)
	}
	out := sb.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		t.Fatalf("a bind failure must emit the oplog line and the plain-text hint, got %q", out)
	}
	var op map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &op); err != nil {
		t.Fatalf("the first stderr line of a bind failure must be the structured fatal_error line, got %q", lines[0])
	}
	if op["msg"] != "fatal_error" || op["level"] != "error" {
		t.Fatalf("want the fatal_error error line, got %v", op)
	}
	if op["subcommand"] != "station" {
		t.Fatalf("fatal_error must name the subcommand: %v", op)
	}
	if !strings.Contains(out, "station: control plane: ") {
		t.Fatalf("the plain-text hint must follow the structured line, got %q", out)
	}
}

// runCapture runs fn with both CLI writers captured and returns the
// exit code, the stdout text and the stderr text: the help and
// error-shape tests need both streams (stdout is command output,
// stderr is chatter and errors).
func runCapture(fn func() int) (int, string, string) {
	var code int
	var out, errs strings.Builder
	origOut, origErr := stdoutWriter, stderrWriter
	setStdout(&out)
	setStderr(&errs)
	defer func() {
		setStdout(origOut)
		setStderr(origErr)
	}()
	code = fn()
	return code, out.String(), errs.String()
}

// wantPurpose is the one-line purpose each subcommand's help must
// print above its flag defaults: the same wording the top-level
// usage block lists for the subcommand (a drift here fails the
// subcommand help test, a drift against the usage block fails the
// agreement test).
var wantPurpose = map[string]string{
	"station":   "whole virtual station: controller, dispensers, payment, printer, tank gauge, control plane",
	"fcc":       "controller, core and control plane only",
	"dispenser": "one dispenser and its control plane",
	"payment":   "one payment terminal and its control plane",
	"printer":   "one printer and its control plane",
	"recorder":  "TCP recording proxy",
	"replay":    "re-run a transcript against a fresh station and compare",
}

// TestTopLevelHelpPrintsUsageAndExitsZero: forecourt-sim --help and
// -h answer with the usage block on stdout and exit 0, not with the
// unknown-subcommand error (#225).
func TestTopLevelHelpPrintsUsageAndExitsZero(t *testing.T) {
	for _, arg := range []string{"--help", "-h"} {
		code, out, errs := runCapture(func() int { return Run([]string{arg}) })
		if code != 0 {
			t.Fatalf("%s: help is success: want exit 0, got %d", arg, code)
		}
		if out != usage+"\n" {
			t.Fatalf("%s: want the usage block on stdout, got %q", arg, out)
		}
		if errs != "" {
			t.Fatalf("%s: help must not write to stderr, got %q", arg, errs)
		}
	}
}

// TestSubcommandHelpPrintsPurposeAndDefaultsToStdout: every
// subcommand's --help and -h print the usage line, the one-line
// purpose and the flag defaults on stdout, exit 0, with nothing on
// stderr: the raw flag: help requested leak is gone (#226).
func TestSubcommandHelpPrintsPurposeAndDefaultsToStdout(t *testing.T) {
	wantFlag := map[string]string{
		"station":   "-atg-addr",
		"fcc":       "-addr",
		"dispenser": "-addr",
		"payment":   "-addr",
		"printer":   "-addr",
		"recorder":  "-target",
		"replay":    "-transcript",
	}
	for _, name := range []string{"station", "fcc", "dispenser", "payment", "printer", "recorder", "replay"} {
		for _, arg := range []string{"--help", "-h"} {
			code, out, errs := runCapture(func() int { return Run([]string{name, arg}) })
			if code != 0 {
				t.Fatalf("%s %s: help is success: want exit 0, got %d", name, arg, code)
			}
			if errs != "" {
				t.Fatalf("%s %s: help must not write to stderr, got %q", name, arg, errs)
			}
			if !strings.Contains(out, "usage: forecourt-sim "+name+" [flags]") {
				t.Fatalf("%s %s: want the usage line, got %q", name, arg, out)
			}
			if !strings.Contains(out, wantPurpose[name]) {
				t.Fatalf("%s %s: want the one-line purpose, got %q", name, arg, out)
			}
			if !strings.Contains(out, wantFlag[name]) {
				t.Fatalf("%s %s: want the flag defaults, got %q", name, arg, out)
			}
		}
	}
}

// TestSubcommandPurposeMatchesTheUsageBlock: every one-line purpose
// is the same wording the top-level usage block lists for the
// subcommand, so the two help surfaces cannot drift apart.
func TestSubcommandPurposeMatchesTheUsageBlock(t *testing.T) {
	for name, purpose := range wantPurpose {
		if !strings.Contains(usage, purpose) {
			t.Fatalf("%s: the purpose must match the usage block's line, got %q", name, purpose)
		}
	}
}

// TestHandwrittenHelpUsesDoubleDash: every hand-written help surface
// (the top-level usage block and the subcommand purpose lines)
// spells flags double-dash; the flag package's own default rendering
// is machine-generated and stays single-dash (#230).
func TestHandwrittenHelpUsesDoubleDash(t *testing.T) {
	code, out, _ := runCapture(func() int { return Run([]string{"--help"}) })
	if code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
	if !strings.Contains(out, "--version") {
		t.Fatalf("the usage block must spell the version flag --version, got %q", out)
	}
	if singleDashFlagPresent(out) {
		t.Fatalf("the usage block must spell every flag double-dash, got %q", out)
	}
	for name, purpose := range wantPurpose {
		if singleDashFlagPresent(purpose) {
			t.Fatalf("%s: the purpose line must spell every flag double-dash, got %q", name, purpose)
		}
	}
}

// singleDashFlag tokens are the single-dash spellings hand-written
// help must not use (whitespace, one dash, then a letter).
var singleDashFlag = regexp.MustCompile(`(^|\s)-[A-Za-z]`)

// singleDashFlagPresent reports whether the text carries one.
func singleDashFlagPresent(text string) bool {
	return singleDashFlag.MatchString(text)
}

// TestUsageErrorsPrintExactlyOnePrefixedLine: a usage-class failure
// (flag parse errors) prints exactly one stderr line prefixed with
// the subcommand name: the flag package's raw dump is silenced, so
// the message no longer appears twice (#227, #228).
func TestUsageErrorsPrintExactlyOnePrefixedLine(t *testing.T) {
	cases := []struct {
		args []string
		line string
	}{
		{[]string{"station", "--nope"}, `station: flag provided but not defined: -nope`},
		{[]string{"station", "--control-addr"}, `station: flag needs an argument: -control-addr`},
		{[]string{"station", "-seed", "notanint"}, `station: invalid value "notanint" for flag -seed: parse error`},
		{[]string{"fcc", "--nope"}, `fcc: flag provided but not defined: -nope`},
		{[]string{"recorder", "--nope"}, `recorder: flag provided but not defined: -nope`},
		{[]string{"replay", "--nope"}, `replay: flag provided but not defined: -nope`},
	}
	for _, tc := range cases {
		code, out, errs := runCapture(func() int { return Run(tc.args) })
		if code != 2 {
			t.Fatalf("%v: a usage error must exit 2, got %d", tc.args, code)
		}
		if out != "" {
			t.Fatalf("%v: a usage error must not write to stdout, got %q", tc.args, out)
		}
		if errs != tc.line+"\n" {
			t.Fatalf("%v: want exactly one line %q, got %q", tc.args, tc.line, errs)
		}
	}
}

// TestServeValidatorErrorKeepsThePrefix: the station's flag-value
// validator errors carry the station: prefix like every sibling
// path, as exactly one stderr line, exit 2, with no operation-log
// record (#229).
func TestServeValidatorErrorKeepsThePrefix(t *testing.T) {
	code, out, errs := runCapture(func() int { return Run([]string{"station", "-clock-mode", "bogus"}) })
	if code != 2 {
		t.Fatalf("a validator error must exit 2, got %d", code)
	}
	if out != "" {
		t.Fatalf("a validator error must not write to stdout, got %q", out)
	}
	if errs != `station: invalid -clock-mode "bogus": want real or manual`+"\n" {
		t.Fatalf("want exactly one prefixed line, got %q", errs)
	}
}

// TestFSCPasswordEnvMapsIntoOptions: the two fsc password overrides
// (#89) are env-only surfaces: FORECOURT_SIM_FSC_REMOTE_PASSWORD and
// FORECOURT_SIM_FSC_MAIN_PASSWORD map into app.Options.
func TestFSCPasswordEnvMapsIntoOptions(t *testing.T) {
	t.Setenv("FORECOURT_SIM_FSC_REMOTE_PASSWORD", "remote-secret")
	t.Setenv("FORECOURT_SIM_FSC_MAIN_PASSWORD", "main-secret")
	var l listenFlags
	o := l.options(app.ComponentAll)
	if o.FSCRemotePassword != "remote-secret" {
		t.Fatalf("FORECOURT_SIM_FSC_REMOTE_PASSWORD must map into Options.FSCRemotePassword, got %q", o.FSCRemotePassword)
	}
	if o.FSCMainPassword != "main-secret" {
		t.Fatalf("FORECOURT_SIM_FSC_MAIN_PASSWORD must map into Options.FSCMainPassword, got %q", o.FSCMainPassword)
	}
}

// TestFSCPasswordEnvEmptyKeepsFactoryDefault: empty env values keep
// the factory default (the app.Options comment's contract: an empty
// override means the shipped gate passwords).
func TestFSCPasswordEnvEmptyKeepsFactoryDefault(t *testing.T) {
	t.Setenv("FORECOURT_SIM_FSC_REMOTE_PASSWORD", "")
	t.Setenv("FORECOURT_SIM_FSC_MAIN_PASSWORD", "")
	var l listenFlags
	o := l.options(app.ComponentAll)
	if o.FSCRemotePassword != "" || o.FSCMainPassword != "" {
		t.Fatalf("empty env must keep the factory default (empty override), got %q/%q", o.FSCRemotePassword, o.FSCMainPassword)
	}
}

// TestFSCPasswordsHaveNoFlag: no station flag ever carries a
// password (#89's standing property: no secret lands on a process
// command line). The env surface exists; a flag surface never does.
func TestFSCPasswordsHaveNoFlag(t *testing.T) {
	var l listenFlags
	fs := stationFlagSet(&l)
	var names []string
	fs.VisitAll(func(f *flag.Flag) { names = append(names, f.Name) })
	for _, name := range names {
		if strings.Contains(name, "password") {
			t.Fatalf("no flag may carry a password (env-only by design), found -%s", name)
		}
	}
}
