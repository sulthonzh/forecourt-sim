// SPDX-License-Identifier: Apache-2.0
// Package cli wires the subcommands and flags of the single
// forecourt-sim binary.
package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/atg"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
	"github.com/sulthonzh/forecourt-sim/internal/recording"
	"github.com/sulthonzh/forecourt-sim/internal/version"
)

const usage = `forecourt-sim: open-source forecourt equipment simulators

usage: forecourt-sim <subcommand> [flags]

subcommands:
  station    whole virtual station: controller, dispensers, payment, printer, tank gauge, control plane
  fcc        controller, core and control plane only
  dispenser  one dispenser and its control plane
  payment    one payment terminal and its control plane
  printer    one printer and its control plane
  recorder   TCP recording proxy
  replay     re-run a transcript against a fresh station and compare

Every listener binds 127.0.0.1 unless its address flag says otherwise.
The control plane has no authentication: never expose it beyond the host.
forecourt-sim --version prints the product version and exits.`

// Loopback is the default host of every listener.
const Loopback = "127.0.0.1"

// stderrWriter is where usage and errors go (tests swap it).
var stderrWriter io.Writer = os.Stderr

func setStderr(w io.Writer) { stderrWriter = w }

// stdoutWriter is where command output goes: the --version line
// (tests swap it).
var stdoutWriter io.Writer = os.Stdout

func setStdout(w io.Writer) { stdoutWriter = w }

// subcommandPurpose is the one-line purpose each subcommand's
// --help prints above its flag defaults. The wording matches the
// usage block's subcommand list; a test pins the agreement so the
// two help surfaces cannot drift apart.
var subcommandPurpose = map[string]string{
	"station":   "whole virtual station: controller, dispensers, payment, printer, tank gauge, control plane",
	"fcc":       "controller, core and control plane only",
	"dispenser": "one dispenser and its control plane",
	"payment":   "one payment terminal and its control plane",
	"printer":   "one printer and its control plane",
	"recorder":  "TCP recording proxy",
	"replay":    "re-run a transcript against a fresh station and compare",
}

// helpRequested reports whether the arguments ask for help: the
// subcommand run functions pre-scan for it before fs.Parse so the
// flag package never sees -h or --help (its raw flag: help
// requested error and its usage dump are not help output).
func helpRequested(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

// printSubcommandHelp writes the hand-written subcommand help: the
// usage line, the one-line purpose and the flag defaults, all on
// stdout. Help is success, not an error: exit 0, nothing on stderr.
func printSubcommandHelp(fs *flag.FlagSet, purpose string) {
	fmt.Fprintf(stdoutWriter, "usage: forecourt-sim %s [flags]\n\n%s\n\n", fs.Name(), purpose)
	fs.SetOutput(stdoutWriter)
	fs.PrintDefaults()
}

type listenFlags struct {
	addr, dispAddr, payAddr, printAddr, ctlAddr string
	atgAddr, atgProfile, atgSecurity            string
	fscAddr, fscPath                            string
	seed                                        int64
	clockMode                                   string
	speed                                       float64
	fillMode                                    string
	scenario, record, dataDir, cfg              string
	controlRateLimit                            int
}

func addCommon(fs *flag.FlagSet, l *listenFlags) {
	fs.StringVar(&l.cfg, "config", "", "station configuration file (empty uses the embedded default)")
	fs.Int64Var(&l.seed, "seed", 2027, "deterministic seed")
	fs.StringVar(&l.clockMode, "clock-mode", "real", "real or manual (manual advances only via the control plane)")
	fs.Float64Var(&l.speed, "clock-speed", 1.0, "virtual seconds per real second in real mode")
	fs.StringVar(&l.fillMode, "fill-mode", "realtime", "realtime or instant")
	fs.StringVar(&l.scenario, "scenario", "", "scenario name (built-in) or path to a scenario JSON file")
	fs.StringVar(&l.record, "record", "", "write a transcript to this path")
	fs.StringVar(&l.dataDir, "data", "", "directory for receipts and the ledger (empty disables files)")
	fs.IntVar(&l.controlRateLimit, "control-rate-limit", 100, "control plane requests per second per connection, the abuse bound of the unauthenticated plane (0 disables)")
}

// stationFlagSet registers the station's address flags.
func stationFlagSet(l *listenFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("station", flag.ContinueOnError)
	addCommon(fs, l)
	fs.StringVar(&l.addr, "fcc-addr", Loopback+":17001", "controller TCP (NDJSON) listen address")
	fs.StringVar(&l.dispAddr, "dispenser-addr", Loopback+":17010", "dispenser TCP (NDJSON) listen address")
	fs.StringVar(&l.payAddr, "payment-addr", Loopback+":17020", "payment terminal TCP (NDJSON) listen address")
	fs.StringVar(&l.printAddr, "printer-addr", Loopback+":17030", "printer raw TCP (ESC/POS) listen address")
	fs.StringVar(&l.ctlAddr, "control-addr", Loopback+":17100", "control plane HTTP listen address (separate listener, no authentication)")
	fs.StringVar(&l.atgAddr, "atg-addr", "auto", "tank gauge listen address (auto: 17040, or 8001 with the franklin profile; empty disables the gauge)")
	fs.StringVar(&l.atgProfile, "atg-profile", atg.ProfileTLS2, "tank gauge profile: tls2, tls-250, franklin or tls-hld")
	fs.StringVar(&l.atgSecurity, "atg-security", "", "tank gauge serial security code (6 digits, tls-hld only; empty leaves the switch open)")
	fs.StringVar(&l.fscAddr, "fsc-addr", "", "fleet controller command line TCP listen address (auto: 17050; empty disables the listener)")
	fs.StringVar(&l.fscPath, "fsc-path", "ethernet", "fleet controller session path: ethernet, modem or direct")
	return fs
}

// componentFlagSet registers a single device's address flags.
func componentFlagSet(name string, l *listenFlags) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	addCommon(fs, l)
	fs.StringVar(&l.addr, "addr", components[name].devAddr, "device listen address")
	fs.StringVar(&l.ctlAddr, "control-addr", Loopback+":17100", "control plane HTTP listen address (separate listener, no authentication)")
	return fs
}

// options builds the app options; -addr goes to the listener of the
// selected component.
func (l listenFlags) options(c app.Component) app.Options {
	var listen app.Listen
	switch c {
	case app.ComponentFCC:
		listen = app.Listen{FCC: l.addr, Control: l.ctlAddr}
	case app.ComponentDispenser:
		listen = app.Listen{Dispenser: l.addr, Control: l.ctlAddr}
	case app.ComponentPayment:
		listen = app.Listen{Payment: l.addr, Control: l.ctlAddr}
	case app.ComponentPrinter:
		listen = app.Listen{Printer: l.addr, Control: l.ctlAddr}
	default:
		listen = app.Listen{FCC: l.addr, Dispenser: l.dispAddr, Payment: l.payAddr,
			Printer: l.printAddr, Control: l.ctlAddr, ATG: l.atgAddr, FSC: l.fscAddr}
	}
	return app.Options{
		Seed: l.seed, ClockMode: l.clockMode, Speed: l.speed, FillMode: l.fillMode,
		Scenario: l.scenario, Record: l.record, DataDir: l.dataDir, Component: c,
		ATGProfile:  l.atgProfile,
		ATGSecurity: l.atgSecurity,
		FSCPath:     l.fscPath,
		// the fsc password gates are env-only by design (#89): no
		// flag exists, so no secret ever lands on a process command
		// line. Empty or unset keeps the factory default (the
		// app.Options comment's contract).
		FSCRemotePassword: os.Getenv("FORECOURT_SIM_FSC_REMOTE_PASSWORD"),
		FSCMainPassword:   os.Getenv("FORECOURT_SIM_FSC_MAIN_PASSWORD"),
		Listen:            listen,
		ControlRateLimit:  l.controlRateLimit,
		// the operation log lands on the process stderr (stderrWriter
		// is os.Stderr in the binary and the seam the tests swap)
		Log: oplog.New(stderrWriter),
	}
}

// Run dispatches a subcommand and returns the process exit code.
func Run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(stderrWriter, usage)
		return 2
	}
	if args[0] == "--version" || args[0] == "-version" {
		fmt.Fprintln(stdoutWriter, version.Value)
		return 0
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(stdoutWriter, usage)
		return 0
	}
	var (
		code int
		err  error
	)
	switch args[0] {
	case "station":
		code, err = runStation(args[1:])
	case "fcc", "dispenser", "payment", "printer":
		code, err = runComponent(args[1:], components[args[0]])
	case "recorder":
		code, err = runRecorder(args[1:])
	case "replay":
		code, err = runReplay(args[1:])
	default:
		fmt.Fprintf(stderrWriter, "unknown subcommand %q\n\n%s\n", args[0], usage)
		return 2
	}
	if err != nil {
		if code == 2 {
			// usage-class failures print exactly one prefixed line:
			// the flag package's raw dump is silenced (SetOutput),
			// and the JSON operation log is for runtime failures only
			fmt.Fprintf(stderrWriter, "%s: %v\n", args[0], err)
			return code
		}
		// the structured line lands first: a boot failure is
		// observable in the JSON operation log (RUNBOOK's stderr
		// contract), the plain-text hint follows for the operator
		oplog.New(stderrWriter).Log("error", "fatal_error", map[string]any{
			"subcommand": args[0],
			"error":      err.Error(),
		})
		fmt.Fprintf(stderrWriter, "%s: %v\n", args[0], err)
	}
	return code
}

func runStation(args []string) (int, error) {
	var l listenFlags
	fs := stationFlagSet(&l)
	if helpRequested(args) {
		printSubcommandHelp(fs, subcommandPurpose["station"])
		return 0, nil
	}
	// the flag package's raw parse errors and usage dumps are silenced:
	// a usage-class failure prints exactly one prefixed line in Run
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	l.atgAddr = resolveAtgAddr(l.atgProfile, l.atgAddr)
	l.fscAddr = resolveFscAddr(l.fscAddr)
	return serve(l, app.ComponentAll)
}

// resolveFscAddr maps the auto address to the simulator's reserved
// fleet controller port 17050. An explicit address wins; an empty
// address disables the opt-in listener.
func resolveFscAddr(addr string) string {
	if addr == "auto" {
		return Loopback + ":17050"
	}
	return addr
}

// resolveAtgAddr maps the auto address to the profile's documented
// port: 17040 is the simulator's reserved gauge port, 8001 is the
// Franklin documented Veeder-Root compatible port. An explicit
// address wins; an empty address disables the gauge.
func resolveAtgAddr(profile, addr string) string {
	if addr != "auto" {
		return addr
	}
	if profile == atg.ProfileFranklin {
		return Loopback + ":8001"
	}
	return Loopback + ":17040"
}

type component struct {
	name    string
	device  app.Component
	devAddr string
}

var components = map[string]component{
	"fcc":       {name: "fcc", device: app.ComponentFCC, devAddr: Loopback + ":17001"},
	"dispenser": {name: "dispenser", device: app.ComponentDispenser, devAddr: Loopback + ":17010"},
	"payment":   {name: "payment", device: app.ComponentPayment, devAddr: Loopback + ":17020"},
	"printer":   {name: "printer", device: app.ComponentPrinter, devAddr: Loopback + ":17030"},
}

func runComponent(args []string, c component) (int, error) {
	var l listenFlags
	fs := componentFlagSet(c.name, &l)
	if helpRequested(args) {
		printSubcommandHelp(fs, subcommandPurpose[c.name])
		return 0, nil
	}
	// the flag package's raw parse errors and usage dumps are silenced:
	// a usage-class failure prints exactly one prefixed line in Run
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	return serve(l, c.device)
}

// validateFlags checks the values the common flags accept. The
// speed range matches the control plane's own clock endpoint.
func validateFlags(l listenFlags) error {
	if l.clockMode != "real" && l.clockMode != "manual" {
		return fmt.Errorf("invalid -clock-mode %q: want real or manual", l.clockMode)
	}
	if l.speed < 0.1 || l.speed > 100 {
		return fmt.Errorf("invalid -clock-speed %v: want 0.1 to 100", l.speed)
	}
	if l.fillMode != "realtime" && l.fillMode != "instant" {
		return fmt.Errorf("invalid -fill-mode %q: want realtime or instant", l.fillMode)
	}
	switch l.atgProfile {
	case "", atg.ProfileTLS2, atg.ProfileTLS250, atg.ProfileFranklin, atg.ProfileTLSHLD:
	default:
		return fmt.Errorf("invalid -atg-profile %q: want tls2, tls-250, franklin or tls-hld", l.atgProfile)
	}
	if l.atgSecurity != "" {
		if len(l.atgSecurity) != 6 {
			return fmt.Errorf("invalid -atg-security %q: want 6 digits", l.atgSecurity)
		}
		for _, c := range l.atgSecurity {
			if c < '0' || c > '9' {
				return fmt.Errorf("invalid -atg-security %q: want 6 digits", l.atgSecurity)
			}
		}
	}
	switch l.fscPath {
	case "", "ethernet", "modem", "direct":
	default:
		return fmt.Errorf("invalid -fsc-path %q: want ethernet, modem or direct", l.fscPath)
	}
	if l.controlRateLimit < 0 {
		return fmt.Errorf("invalid -control-rate-limit %d: want 0 or more", l.controlRateLimit)
	}
	return nil
}

func serve(l listenFlags, c app.Component) (int, error) {
	if err := validateFlags(l); err != nil {
		// usage-class: Run's tail prints the one prefixed line
		return 2, err
	}
	st, err := app.Load(l.cfg, l.options(c))
	if err != nil {
		return 1, err
	}
	// SIGINT and SIGTERM end Serve the way a cancelled context does:
	// the listeners close, the station_stopped line lands in the
	// operation log and the transcript gets its end record, so a
	// transcript a user stops with Ctrl+C stays replayable.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return st.Serve(ctx)
}

// recorderFlags are the recorder proxy's flags.
type recorderFlags struct {
	listen, target, out, endpoint    *string
	targetTimeout, targetIdleTimeout *time.Duration
	breakerThreshold                 *int
	breakerCooldown                  *time.Duration
}

// recorderFlagSet registers the recorder proxy's flags.
func recorderFlagSet() (*flag.FlagSet, *recorderFlags) {
	fs := flag.NewFlagSet("recorder", flag.ContinueOnError)
	f := &recorderFlags{
		listen:            fs.String("listen", Loopback+":17501", "proxy listen address"),
		target:            fs.String("target", "", "target address to forward to (required)"),
		out:               fs.String("out", "capture.ndjson", "transcript output path"),
		endpoint:          fs.String("endpoint", "fcc", "endpoint kind for records: fcc, dispenser, payment, printer"),
		targetTimeout:     fs.Duration("target-timeout", 5*time.Second, "dial and upstream write deadline (0 disables)"),
		targetIdleTimeout: fs.Duration("target-idle-timeout", 5*time.Minute, "close a silent upstream after this idle time (0 disables)"),
		breakerThreshold:  fs.Int("breaker-threshold", 5, "consecutive dial or idle failures before the breaker opens (0 disables)"),
		breakerCooldown:   fs.Duration("breaker-cooldown", 30*time.Second, "how long the open breaker sheds before its single half-open probe"),
	}
	return fs, f
}

// config builds the proxy configuration from the parsed flags. The
// operation log lands on the process stderr (stderrWriter is
// os.Stderr in the binary and the seam the tests swap).
func (f *recorderFlags) config() recording.ProxyConfig {
	return recording.ProxyConfig{
		Listen: *f.listen, Target: *f.target, Out: *f.out, Endpoint: *f.endpoint,
		DialTimeout: *f.targetTimeout, IdleTimeout: *f.targetIdleTimeout,
		BreakerThreshold: *f.breakerThreshold, BreakerCooldown: *f.breakerCooldown,
		Log: oplog.New(stderrWriter),
	}
}

// validate checks the recorder flags; a negative value is invalid
// everywhere (zero disables, the flag help says so).
func (f *recorderFlags) validate() error {
	if *f.targetTimeout < 0 {
		return fmt.Errorf("invalid -target-timeout %s: want 0 or more", *f.targetTimeout)
	}
	if *f.targetIdleTimeout < 0 {
		return fmt.Errorf("invalid -target-idle-timeout %s: want 0 or more", *f.targetIdleTimeout)
	}
	if *f.breakerThreshold < 0 {
		return fmt.Errorf("invalid -breaker-threshold %d: want 0 or more", *f.breakerThreshold)
	}
	if *f.breakerCooldown < 0 {
		return fmt.Errorf("invalid -breaker-cooldown %s: want 0 or more", *f.breakerCooldown)
	}
	return nil
}

func runRecorder(args []string) (int, error) {
	fs, f := recorderFlagSet()
	if helpRequested(args) {
		printSubcommandHelp(fs, subcommandPurpose["recorder"])
		return 0, nil
	}
	// the flag package's raw parse errors and usage dumps are silenced:
	// a usage-class failure prints exactly one prefixed line in Run
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	if *f.target == "" {
		fmt.Fprintln(stderrWriter, "recorder: -target is required")
		return 2, nil
	}
	if err := f.validate(); err != nil {
		fmt.Fprintln(stderrWriter, "recorder: "+err.Error())
		return 2, nil
	}
	// The proxy honours its context: SIGINT and SIGTERM close the
	// listener and the transcript gets its end record.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return recording.Proxy(ctx, f.config())
}

func runReplay(args []string) (int, error) {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	transcript := fs.String("transcript", "", "transcript file to replay (required)")
	if helpRequested(args) {
		printSubcommandHelp(fs, subcommandPurpose["replay"])
		return 0, nil
	}
	// the flag package's raw parse errors and usage dumps are silenced:
	// a usage-class failure prints exactly one prefixed line in Run
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	if *transcript == "" {
		fmt.Fprintln(stderrWriter, "replay: -transcript is required")
		return 2, nil
	}
	rep, err := recording.ReplayFile(*transcript)
	if err != nil {
		return 1, err
	}
	fmt.Printf("replay: %d inputs, %d outputs, %d matched, %d mismatched\n",
		rep.Inputs, rep.Outputs, rep.Matched, rep.Mismatched)
	if rep.Mismatched > 0 {
		return 1, nil
	}
	return 0, nil
}
