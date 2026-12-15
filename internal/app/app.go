// SPDX-License-Identifier: Apache-2.0
// Package app assembles the station: listeners, faults, snapshots,
// the scenario engine, the gauge sampler, the flow ticker and the
// HTTP control plane.
package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/assets"
	"github.com/sulthonzh/forecourt-sim/internal/atg"
	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/control"
	"github.com/sulthonzh/forecourt-sim/internal/core"
	"github.com/sulthonzh/forecourt-sim/internal/dispenser"
	"github.com/sulthonzh/forecourt-sim/internal/fcc"
	"github.com/sulthonzh/forecourt-sim/internal/fp"
	"github.com/sulthonzh/forecourt-sim/internal/fsc"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
	"github.com/sulthonzh/forecourt-sim/internal/oracle"
	"github.com/sulthonzh/forecourt-sim/internal/payment"
	"github.com/sulthonzh/forecourt-sim/internal/printer"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// Component selects which listeners a station process starts.
type Component int

// The component values.
const (
	ComponentAll Component = iota
	ComponentFCC
	ComponentDispenser
	ComponentPayment
	ComponentPrinter
	ComponentNone
)

// Listen holds the addresses of the listeners.
type Listen struct {
	FCC       string
	Dispenser string
	Payment   string
	Printer   string
	Control   string
	ATG       string
	FSC       string
}

// Options configures one station process.
type Options struct {
	Seed        int64
	ClockMode   string // real or manual
	Speed       float64
	FillMode    string // realtime or instant
	Component   Component
	Scenario    string
	Record      string
	DataDir     string
	ATGProfile  string // tls2, tls-250, franklin or tls-hld
	ATGSecurity string // 6 digits; empty leaves the HLD switch open
	// FSCPath is the fleet controller session path: ethernet, modem
	// or direct (default ethernet).
	FSCPath string
	// The fleet controller password gates; empty keeps the factory
	// default. Fidelity, not a security boundary: the listener is
	// opt-in and loopback by default.
	FSCRemotePassword string
	FSCMainPassword   string
	Listen            Listen
	// Log is the operation log; nil (the library default) is silent
	// and the cli wires stderr.
	Log *oplog.Logger
	// ControlRateLimit is the control plane's per-connection request
	// rate, the abuse bound of the unauthenticated plane. Zero (the
	// library default) disables it; the cli default is 100.
	ControlRateLimit int
}

// Station is one assembled virtual station process.
type Station struct {
	o         Options
	doc       contract.StationDocument
	clk       *clock.Clock
	core      *core.Station
	fps       []*fp.Machine
	byFp      map[string]*fp.Machine
	dispenser map[string]*dispenser.Dispenser
	term      *payment.Terminal
	printer   *printer.Printer
	fccSvc    *fcc.Service
	atg       *atg.Gauge
	fscCtrl   *fsc.Controller

	gauge   map[string]oracle.Reading
	gaugeMu sync.Mutex

	faultsMu sync.Mutex
	faults   map[string]bool

	seqMu sync.Mutex
	seq   int64

	// engineMu guards flowNext and gaugeNext: the tickers write
	// them from the clock callbacks, the snapshot reads them from
	// the control plane, and the restore writes them - three
	// goroutines that previously shared no lock on these fields.
	engineMu  sync.Mutex
	flowNext  int64
	gaugeNext int64

	scenarioMu      sync.Mutex
	scenario        contract.Scenario
	scenarioStart   int64
	scenarioNext    int
	scenarioCancels []func()

	speedMu sync.Mutex
	speed   float64

	dispConns  connSet
	payConns   connSet
	printConns connSet

	// controlConns tracks the live control plane connections (the
	// cap of the wrapped listener).
	controlConns connSet

	m *stationMetrics

	listenersMu sync.Mutex
	listeners   map[string]net.Listener
	// controlSrv is the retained control plane server: closing it
	// (not just its listener) also closes the accepted HTTP
	// connections, so a late keep-alive request cannot append
	// records after the end record.
	controlSrv *http.Server

	snapshotMu    sync.Mutex
	snapshots     map[string]snapshotEntry
	snapOrder     []string
	initial       []byte
	printerAddr   string
	engineCapture func(surface string, env contract.Envelope)

	rec     *transcript
	recPath string
	log     *oplog.Logger
	limiter *control.Limiter
}

// epochConstant is the fixed virtual epoch.
const epochConstant = "2027-01-01T00:00:00.000Z"

type snapshotEntry struct {
	meta  contract.Snapshot
	state []byte
}

type connSet struct {
	mu     sync.Mutex
	m      map[int64]server.Conn
	closed bool
}

// add registers the connection, or closes it at once when the set is
// already closed: a connection accepted in the window between the
// shutdown sweep and its own registration would otherwise be served
// forever with no owner left to close it.
func (cs *connSet) add(c server.Conn) {
	cs.mu.Lock()
	if cs.closed {
		cs.mu.Unlock()
		_ = c.Close()
		return
	}
	cs.m[c.ID()] = c
	cs.mu.Unlock()
}

func (cs *connSet) remove(c server.Conn) {
	cs.mu.Lock()
	delete(cs.m, c.ID())
	cs.mu.Unlock()
}

func (cs *connSet) each(fn func(server.Conn)) {
	cs.mu.Lock()
	all := make([]server.Conn, 0, len(cs.m))
	for _, c := range cs.m {
		all = append(all, c)
	}
	cs.mu.Unlock()
	for _, c := range all {
		fn(c)
	}
}

// closeAll marks the set closed and closes every registered
// connection; a connection registering afterwards closes itself in
// add, so every accepted connection is closed exactly once.
func (cs *connSet) closeAll() {
	cs.mu.Lock()
	cs.closed = true
	all := make([]server.Conn, 0, len(cs.m))
	for _, c := range cs.m {
		all = append(all, c)
	}
	cs.m = map[int64]server.Conn{}
	cs.mu.Unlock()
	for _, c := range all {
		_ = c.Close()
	}
}

// count is the number of live connections in the set.
func (cs *connSet) count() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.m)
}

// Load assembles a station from a configuration file (empty uses the
// embedded default).
func Load(cfgPath string, o Options) (*Station, error) {
	raw := assets.StationDefault
	if cfgPath != "" {
		b, err := os.ReadFile(cfgPath)
		if err != nil {
			return nil, fmt.Errorf("load config: %w", err)
		}
		raw = b
	}
	var doc contract.StationDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	return LoadWithDoc(doc, o)
}

// LoadWithDoc assembles a station from an already decoded document
// (the replay engine rebuilds the station from the transcript header).
func LoadWithDoc(doc contract.StationDocument, o Options) (*Station, error) {
	if o.ClockMode == "" {
		o.ClockMode = "real"
	}
	if o.Speed == 0 {
		o.Speed = 1.0
	}
	if o.FillMode == "" {
		o.FillMode = "realtime"
	}
	if o.DataDir != "" {
		if err := os.MkdirAll(o.DataDir, 0o755); err != nil {
			return nil, fmt.Errorf("data dir: %w", err)
		}
	}
	clk := clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), o.Seed)
	st, err := core.Load(doc, o.DataDir)
	if err != nil {
		return nil, err
	}
	st.AttachClock(clk)
	s := &Station{
		o:            o,
		doc:          doc,
		clk:          clk,
		core:         st,
		byFp:         map[string]*fp.Machine{},
		dispenser:    map[string]*dispenser.Dispenser{},
		term:         payment.New(clk),
		printer:      printer.New(o.DataDir),
		gauge:        map[string]oracle.Reading{},
		faults:       map[string]bool{},
		dispConns:    connSet{m: map[int64]server.Conn{}},
		payConns:     connSet{m: map[int64]server.Conn{}},
		printConns:   connSet{m: map[int64]server.Conn{}},
		controlConns: connSet{m: map[int64]server.Conn{}},
		listeners:    map[string]net.Listener{},
		snapshots:    map[string]snapshotEntry{},
		speed:        o.Speed,
		recPath:      o.Record,
		m:            newStationMetrics(),
		log:          o.Log,
	}
	// the core surfaces its ledger write errors through the same
	// oplog (nil stays silent)
	st.Log = s.log
	if o.Record != "" {
		scenario := o.Scenario
		if scenario != "" && !strings.HasSuffix(scenario, ".json") {
			// built-in scenario name goes in the header as-is
		} else if scenario != "" {
			scenario = filepath.Base(scenario)
		}
		rec, err := newTranscript(o.Record, o.Seed, epochConstant, scenario, o.FillMode, s.doc, func() string { return s.now() }, s.nextSeq, s.m, s.log)
		if err != nil {
			return nil, fmt.Errorf("record: %w", err)
		}
		s.rec = rec
	}
	for _, f := range doc.FuellingPoints {
		m := fp.New(f.ID, f.Nozzles[0].ID, st, clk, fp.Jitter(clk.Rng()))
		m.SetFillMode(o.FillMode)
		s.fps = append(s.fps, m)
		s.byFp[f.ID] = m
		s.dispenser[f.ID] = dispenser.Wrap(f.ID, m, st, clk)
	}
	s.fccSvc = fcc.NewService(st, clk, s.fps)
	s.atg = atg.New(st, clk, o.ATGProfile)
	if o.ATGSecurity != "" {
		s.atg.SetSecurity(o.ATGSecurity)
	}
	s.fscCtrl = fsc.New(st, clk, fsc.Options{
		Path:           o.FSCPath,
		RemotePassword: o.FSCRemotePassword,
		MainPassword:   o.FSCMainPassword,
		Echo:           true,
		Authorise:      s.authoriseRoute(),
	})
	// the anomaly observers feed the metrics: unknown commands and
	// dropped over-length frames on the two byte-faithful surfaces
	s.fscCtrl.SetObserver(func(event string) {
		switch event {
		case "msg_in":
			s.m.msgIn("fsc")
		case "msg_out":
			s.m.msgOut("fsc")
		case "unknown_command":
			s.m.unknownCmd("fsc")
		case "line_too_long":
			s.m.oversized("fsc")
		case "idle_timeout":
			s.log.Log("warn", "idle_timeout", map[string]any{"listener": "fsc", "idle": fsc.ReadIdleTimeout.String()})
		}
	})
	s.atg.SetObserver(func(event string) {
		switch event {
		case "msg_in":
			s.m.msgIn("atg")
		case "msg_out":
			s.m.msgOut("atg")
		case "unknown_code":
			s.m.unknownCmd("atg")
		case "buffer_overflow":
			s.m.oversized("atg")
		case "idle_timeout":
			s.log.Log("warn", "idle_timeout", map[string]any{"listener": "atg", "idle": atg.ReadIdleTimeout.String()})
		}
	})
	s.printer.SetObserver(func(event string) {
		switch event {
		case "receipt_dropped":
			s.m.printerReceiptDrop()
			s.log.Log("warn", "receipt_dropped", map[string]any{"listener": "printer"})
		}
	})
	if o.ControlRateLimit > 0 {
		s.limiter = control.NewLimiter(o.ControlRateLimit, time.Now)
	}
	// the operation log rides the server package's silent-by-default
	// hook: the latent handler-error path logs the raw error through
	// it instead of putting it on the wire (a nil logger inside the
	// closure stays silent, the oplog package's contract)
	server.OnHandlerError = func(c server.Conn, env contract.Envelope, err error) {
		s.log.Log("error", "handler_error", map[string]any{
			"conn":  c.ID(),
			"type":  env.Type,
			"error": err.Error(),
		})
	}
	if o.ClockMode == "manual" {
		// a manual-clock station stamps the latent handler-error
		// frames from the station clock too: no wall time lands on a
		// deterministic station.
		nowFn := s.now
		server.Now = func() string { return nowFn() }
	} else {
		// a wall-clock station restores the package default: the
		// override is package state, and without the reset a manual
		// station's stamp would leak into every later station in
		// the same process (the test binaries)
		server.Now = func() string { return time.Now().UTC().Format(contract.TsLayout) }
	}
	s.registerGauges()
	// Every controller event reaches the command line transaction
	// buffer twice over, deduped by transaction id: the capture hook
	// carries the control plane and engine emissions (always
	// installed), the frame hook carries the dispatch path of the
	// connected controller sinks. The hooks also count the wire
	// frames and the event broadcasts for the metrics.
	s.fccSvc.SetCapture(func(env contract.Envelope) { s.fscCtrl.Observe(env) })
	hooks := fcc.Hooks{
		OnIn: func(connID int64, env contract.Envelope) {
			s.m.msgIn("fcc")
			if s.rec != nil {
				s.rec.frameIn("fcc_in", "fcc", connID, env)
			}
		},
		// OnEmit fires once per emitted output: a response hands to
		// its one connection, an event fires once before the
		// fan-out. The transcript records one fcc_out per emission
		// (not per subscriber: the replay compares one copy), the
		// same shape the dispenser surface records at drainEngines
		// and the replay engine produces.
		OnEmit: func(env contract.Envelope) {
			if s.rec != nil {
				s.rec.frame("fcc_out", "fcc", 0, env)
			}
		},
		// OnOut fires at hand-off: before the mute check and the socket
		// write, so the out counter and the broadcast stay deterministic
		// (the contract: docs/contract/control.md).
		OnOut: func(connID int64, env contract.Envelope) {
			s.fscCtrl.Observe(env)
			s.m.msgOut("fcc")
			if strings.HasPrefix(env.Type, "event.") {
				s.m.broadcast("fcc")
			}
			if respErrorCode(env) == contract.CodeUnknownType {
				s.m.unknownCmd("fcc")
			}
		},
		OnMuteDrop: func() {
			s.m.muteDropped()
		},
	}
	s.fccSvc.SetHooks(hooks)
	return s, nil
}

// authoriseRoute is the fuelling point authorisation route the SET
// PUMP ON command takes: the body of the control plane authorise
// action with the machine's own nozzle.
func (s *Station) authoriseRoute() func(string, contract.Preset, string) error {
	return func(fp string, preset contract.Preset, user string) error {
		return s.authorise(fp, "", preset, user)
	}
}

// Addresses reports the bound addresses of the started listeners.
func (s *Station) Addresses() map[string]string {
	s.listenersMu.Lock()
	defer s.listenersMu.Unlock()
	out := map[string]string{}
	for name, l := range s.listeners {
		out[name] = l.Addr().String()
	}
	return out
}

// Core exposes the station core (the control plane and tests).
func (s *Station) Core() *core.Station { return s.core }

// Clock exposes the virtual clock.
func (s *Station) Clock() *clock.Clock { return s.clk }

// FCC exposes the controller service.
func (s *Station) FCC() *fcc.Service { return s.fccSvc }

// Dispenser exposes one dispenser surface (tests, replay).
func (s *Station) Dispenser(id string) *dispenser.Dispenser { return s.dispenser[id] }

// Printer exposes the printer parser.
func (s *Station) Printer() *printer.Printer { return s.printer }

// FSC exposes the fleet controller command line simulator.
func (s *Station) FSC() *fsc.Controller { return s.fscCtrl }

func (s *Station) nextSeq() int64 {
	s.seqMu.Lock()
	s.seq++
	n := s.seq
	s.seqMu.Unlock()
	return n
}

func (s *Station) stamp(env *contract.Envelope) contract.Envelope {
	env.Seq = s.nextSeq()
	return *env
}

// Serve starts every listener and blocks until the context ends.
func (s *Station) Serve(ctx context.Context) (int, error) {
	if s.rec != nil {
		// the header precedes every listener: a client that reaches a
		// port the moment it binds must never get its frame recorded
		// first, or the transcript opens mid-stream and replay
		// rejects it. The header content is fixed at load, so writing
		// it before the listeners bind changes nothing but the order.
		s.rec.Header()
		defer s.rec.Close()
	}
	// the startup completes before any listener binds: the state
	// capture, the scenario steps and the engine tickers are all in
	// place when the first port appears, so a caller that observes a
	// bound address and advances the clock meets a fully armed
	// station. Binding first left a window where the whole run could
	// advance before the arming landed: the golden scenario then
	// fired nothing and the determinism guarantee broke under
	// scheduler pressure.
	s.initial = s.captureState()
	if s.o.Scenario != "" {
		if err := s.StartScenario(s.o.Scenario); err != nil {
			return 1, err
		}
	}
	s.ArmEngines()
	if err := s.startListeners(); err != nil {
		// a listener that bound before the failure must not stay
		// open behind the error return: the cli exits, but an
		// embedder keeps the sockets (and the control server)
		s.closeListeners()
		return 1, err
	}
	if s.o.ClockMode == "real" {
		go s.wallDriver(ctx)
	}
	<-ctx.Done()
	s.closeListeners()
	s.log.Log("info", "station_stopped", nil)
	return 0, nil
}

// controlReadTimeout bounds the whole request read of a control
// connection: the headers first (fail fast with 408) and then the
// body. The rate limiter only sees completed requests and a handler
// holds its goroutine until the body ends, so a stalled request
// would otherwise sit outside every bound the plane has; this
// deadline is what closes it. It also bounds the idle time of a
// keep-alive connection between requests.
var controlReadTimeout = 10 * time.Second

// ArmEngines starts the flow ticker and the gauge sampler without the
// listeners (the replay engine drives a listener-free station).
func (s *Station) ArmEngines() {
	s.armFlowTicker()
	s.armGaugeTicker()
}

func (s *Station) closeListeners() {
	s.listenersMu.Lock()
	listeners := s.listeners
	s.listeners = map[string]net.Listener{}
	srv := s.controlSrv
	s.listenersMu.Unlock()
	for _, l := range listeners {
		l.Close()
	}
	if srv != nil {
		// closes the accepted control plane connections too (the
		// listener above is already closed; srv.Close tolerates
		// that), so a late request cannot record after the end
		srv.Close()
	}
	// A station whose Serve returned must have closed every
	// connection it accepted: the fcc subscribers, the device and
	// printer connections and the one at a time atg and fsc
	// sessions. An embedder that cancels the context owns those
	// sockets; leaving them open made a stopped station's clients
	// hang and raced the determinism test's own teardown (its
	// conn.Close discarded frames the reader had not drained under
	// CPU starvation). The sets sweep under their own lock and arm
	// their closed flag, so a connection accepted in the window
	// between this sweep and its registration closes itself.
	s.fccSvc.CloseSubscribers()
	s.dispConns.closeAll()
	s.payConns.closeAll()
	s.printConns.closeAll()
	s.atg.CloseConn()
	s.fscCtrl.CloseConn()
}

func (s *Station) startListeners() error {
	s.listenersMu.Lock()
	defer s.listenersMu.Unlock()
	_ = s.listeners
	c := s.o.Component
	if s.o.Listen.Control != "" || c == ComponentAll {
		addr := s.o.Listen.Control
		if addr == "" {
			addr = "127.0.0.1:17100"
		}
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("control plane: %w", err)
		}
		s.listeners["control"] = l
		cl := &controlListener{Listener: l, st: s}
		srv := &http.Server{
			Handler:           s.ControlRouter(),
			ReadHeaderTimeout: controlReadTimeout,
			ReadTimeout:       controlReadTimeout,
			ConnState: func(c net.Conn, cs http.ConnState) {
				if cc, ok := c.(*controlConn); ok {
					if cs == http.StateClosed || cs == http.StateHijacked {
						s.controlConns.remove(cc)
					}
				}
			},
		}
		s.controlSrv = srv
		go srv.Serve(cl)
	}
	start := func(name, addr string, fn func(net.Listener)) error {
		if addr == "" {
			return nil
		}
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		s.listeners[name] = l
		if name == "printer" {
			s.printerAddr = l.Addr().String()
		}
		fn(l)
		return nil
	}
	switch c {
	case ComponentAll, ComponentFCC:
		addr := s.o.Listen.FCC
		if addr == "" {
			addr = "127.0.0.1:17001"
		}
		l, err := s.fccSvc.ServeObserved(addr, server.Observer{
			OnShed: func(conn server.Conn) {
				s.m.shedConn("fcc")
				s.log.Log("warn", "connection_shed", map[string]any{"listener": "fcc"})
			},
			OnEnd: func(conn server.Conn, err error) {
				if errors.Is(err, server.ErrFrameTooLarge) {
					s.m.oversized("fcc")
				}
			},
			OnWriteErr: func(conn server.Conn, err error) {
				s.m.writeDrop("fcc")
			},
		})
		if err != nil {
			return fmt.Errorf("fcc: %w", err)
		}
		s.listeners["fcc"] = l
	}
	if c == ComponentAll || c == ComponentDispenser {
		addr := s.o.Listen.Dispenser
		if addr == "" {
			addr = "127.0.0.1:17010"
		}
		if err := start("dispenser", addr, func(l net.Listener) {
			go s.acceptDevice(l, "dispenser", &s.dispConns, s.deviceFrame)
		}); err != nil {
			return err
		}
	}
	if c == ComponentAll || c == ComponentPayment {
		addr := s.o.Listen.Payment
		if addr == "" {
			addr = "127.0.0.1:17020"
		}
		if err := start("payment", addr, func(l net.Listener) {
			go s.acceptDevice(l, "payment", &s.payConns, s.paymentFrame)
		}); err != nil {
			return err
		}
	}
	if c == ComponentAll || c == ComponentPrinter {
		addr := s.o.Listen.Printer
		if addr == "" {
			addr = "127.0.0.1:17030"
		}
		if err := start("printer", addr, func(l net.Listener) {
			go s.acceptPrinter(l)
		}); err != nil {
			return err
		}
	}
	if c == ComponentAll && s.o.Listen.ATG != "" {
		if err := start("atg", s.o.Listen.ATG, func(l net.Listener) {
			go func() { _ = s.atg.ServeOn(l) }()
		}); err != nil {
			return err
		}
	}
	if c == ComponentAll && s.o.Listen.FSC != "" {
		if err := start("fsc", s.o.Listen.FSC, func(l net.Listener) {
			go func() { _ = s.fscCtrl.ServeOn(l) }()
		}); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(s.listeners))
	for name := range s.listeners {
		names = append(names, name)
	}
	sort.Strings(names)
	s.log.Log("info", "station_listening", map[string]any{"listeners": names})
	return nil
}

// reopenPrinter re-opens the printer listener after printer_offline,
// on the same bound address it had before.
func (s *Station) reopenPrinter() {
	s.listenersMu.Lock()
	defer s.listenersMu.Unlock()
	if _, open := s.listeners["printer"]; open {
		return
	}
	if s.o.Component != ComponentAll && s.o.Component != ComponentPrinter {
		return
	}
	addr := s.printerAddr
	if addr == "" {
		addr = s.o.Listen.Printer
	}
	if addr == "" {
		addr = "127.0.0.1:17030"
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return
	}
	s.listeners["printer"] = l
	go s.acceptPrinter(l)
	s.log.Log("info", "printer_listener_reopened", nil)
}

// acceptDevice serves the dispenser or payment NDJSON listener with
// the per-listener connection cap: a connection past the cap is
// accepted, closed at once, sent no bytes and counted.
func (s *Station) acceptDevice(l net.Listener, listener string, set *connSet, frame func(server.Conn, contract.Envelope, *server.ConnMemory)) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		if set.count() >= server.MaxConns {
			conn.Close()
			s.m.shedConn(listener)
			s.log.Log("warn", "connection_shed", map[string]any{"listener": listener})
			continue
		}
		c := newDevConn(conn, func(error) { s.m.writeDrop(listener) })
		set.add(c)
		go func() {
			defer func() {
				c.Close()
				set.remove(c)
			}()
			r := bufio.NewReader(conn)
			mem := server.NewConnMemory()
			for {
				env, err := server.ReadFrame(r)
				if err != nil {
					if errors.Is(err, server.ErrFrameTooLarge) {
						s.m.oversized(listener)
					}
					return
				}
				frame(c, env, mem)
			}
		}()
	}
}

type devConn struct {
	c          net.Conn
	mu         sync.Mutex
	id         int64
	onWriteErr func(error)
}

var devSeq int64
var devSeqMu sync.Mutex

func newDevConn(c net.Conn, onWriteErr func(error)) *devConn {
	devSeqMu.Lock()
	devSeq++
	id := devSeq
	devSeqMu.Unlock()
	return &devConn{c: c, id: id, onWriteErr: onWriteErr}
}

func (d *devConn) WriteFrame(env contract.Envelope) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_ = d.c.SetWriteDeadline(time.Now().Add(server.WriteTimeout))
	err := server.WriteFrame(d.c, env)
	if err != nil {
		// drop the client: closing unblocks the read loop, whose
		// cleanup removes the connection from the set
		_ = d.c.Close()
		if d.onWriteErr != nil {
			d.onWriteErr(err)
		}
	}
	return err
}

func (d *devConn) Close() error { return d.c.Close() }

func (d *devConn) ID() int64 { return d.id }

// deviceFrame handles one dispenser-contract envelope.
func (s *Station) deviceFrame(c server.Conn, env contract.Envelope, mem *server.ConnMemory) {
	s.m.msgIn("dispenser")
	if s.rec != nil {
		s.rec.frameIn("disp_in", "dispenser", c.ID(), env)
	}
	if env.V != 1 {
		s.m.msgOut("dispenser")
		resp := s.errorFrame(env.ID, contract.CodeUnsupportedVersion, "contract version is 1")
		if s.rec != nil {
			s.rec.frame("disp_out", "dispenser", c.ID(), resp)
		}
		_ = c.WriteFrame(resp)
		return
	}
	if stored, ok := mem.Lookup(env.ID); ok && env.ID != "" {
		s.m.msgOut("dispenser")
		// verbatim re-send: the stored envelope carries the stamp
		// the first answer got (fcc canonical: no re-stamp)
		if s.rec != nil {
			s.rec.frame("disp_out", "dispenser", c.ID(), stored)
		}
		_ = c.WriteFrame(stored)
		return
	}
	resp, events := s.dispatchDispenser(env)
	if respErrorCode(resp) == contract.CodeUnknownType {
		s.m.unknownCmd("dispenser")
	}
	// stamp before store: the memory holds the exact bytes the wire
	// saw, so a duplicate re-sends them unchanged
	s.stamp(&resp)
	mem.Store(env.ID, resp)
	s.m.msgOut("dispenser")
	if s.rec != nil {
		s.rec.frame("disp_out", "dispenser", c.ID(), resp)
	}
	_ = c.WriteFrame(resp)
	for i := range events {
		stamped := s.stamp(&events[i])
		// the record precedes the broadcast: a subscriber reading
		// the wire never observes an event whose transcript record
		// is not flushed yet (the same happens-before seam the
		// response records fixed in wave 2b). The stamp still lands
		// first: the record and the wire carry the same envelope.
		if s.rec != nil {
			s.rec.frame("disp_out", "dispenser", c.ID(), stamped)
		}
		s.broadcastDevice(&s.dispConns, "dispenser", stamped)
	}
}

// paymentFrame handles one payment-contract envelope.
func (s *Station) paymentFrame(c server.Conn, env contract.Envelope, mem *server.ConnMemory) {
	s.m.msgIn("payment")
	if s.rec != nil {
		s.rec.frameIn("pay_in", "payment", c.ID(), env)
	}
	if env.V != 1 {
		s.m.msgOut("payment")
		resp := s.errorFrame(env.ID, contract.CodeUnsupportedVersion, "contract version is 1")
		if s.rec != nil {
			s.rec.frame("pay_out", "payment", c.ID(), resp)
		}
		_ = c.WriteFrame(resp)
		return
	}
	if stored, ok := mem.Lookup(env.ID); ok && env.ID != "" {
		s.m.msgOut("payment")
		// verbatim re-send: the stored envelope carries the stamp
		// the first answer got (fcc canonical: no re-stamp)
		if s.rec != nil {
			s.rec.frame("pay_out", "payment", c.ID(), stored)
		}
		_ = c.WriteFrame(stored)
		return
	}
	resp, events := s.dispatchPayment(env)
	if respErrorCode(resp) == contract.CodeUnknownType {
		s.m.unknownCmd("payment")
	}
	// stamp before store: the memory holds the exact bytes the wire
	// saw, so a duplicate re-sends them unchanged
	s.stamp(&resp)
	mem.Store(env.ID, resp)
	s.m.msgOut("payment")
	if s.rec != nil {
		s.rec.frame("pay_out", "payment", c.ID(), resp)
	}
	_ = c.WriteFrame(resp)
	for i := range events {
		stamped := s.stamp(&events[i])
		// record before broadcast, the dispenser seam's twin; the
		// stamp still lands first so the record and the wire carry
		// the same envelope
		if s.rec != nil {
			s.rec.frame("pay_out", "payment", c.ID(), stamped)
		}
		s.broadcastDevice(&s.payConns, "payment", stamped)
	}
}

func (s *Station) errorFrame(id, code, msg string) contract.Envelope {
	data, _ := json.Marshal(contract.ResponseData{OK: false, Error: &contract.Error{Code: code, Message: msg}})
	return contract.Envelope{V: 1, Type: "response", ID: id, Ts: s.now(), Data: data}
}

func (s *Station) okFrame(id string, result any) contract.Envelope {
	raw, _ := json.Marshal(result)
	data, _ := json.Marshal(contract.ResponseData{OK: true, Result: raw})
	return contract.Envelope{V: 1, Type: "response", ID: id, Ts: s.now(), Data: data}
}

func (s *Station) wireErrFrame(id string, err error) contract.Envelope {
	if ce, ok := err.(*core.Error); ok {
		return s.errorFrame(id, ce.Code, ce.Message)
	}
	return s.errorFrame(id, contract.CodeBadRequest, err.Error())
}

func (s *Station) now() string { return s.clk.Now().UTC().Format(contract.TsLayout) }

func (s *Station) machineEvent(msgType string, data any) contract.Envelope {
	b, _ := json.Marshal(data)
	return contract.Envelope{V: 1, Type: msgType, Ts: s.now(), Data: b}
}

// broadcastDevice delivers one event to every connection of a
// surface, counting one broadcast per hand-off (before the write).
func (s *Station) broadcastDevice(set *connSet, surface string, env contract.Envelope) {
	set.each(func(c server.Conn) {
		s.m.broadcast(surface)
		s.m.msgOut(surface)
		_ = c.WriteFrame(env)
	})
}

// dispOf resolves the dispenser a request names (fuelling_point,
// dispenser, or nozzle field when no id was given; only a
// single-dispenser station answers for any id, a multi-dispenser
// station requires a known id). A corrupt payload surfaces the decode
// error: the caller answers bad_request, never a misleading
// not_found.
func (s *Station) dispOf(env contract.Envelope) (*dispenser.Dispenser, error) {
	var probe struct {
		FuellingPoint string `json:"fuelling_point"`
		Dispenser     string `json:"dispenser"`
		Nozzle        string `json:"nozzle"`
	}
	if err := json.Unmarshal(env.Data, &probe); err != nil {
		// a corrupt payload is a bad_request (the plane's other
		// decoders agree), never a misleading not_found
		return nil, err
	}
	id := probe.FuellingPoint
	if id == "" {
		id = probe.Dispenser
	}
	if d := s.dispenser[id]; d != nil {
		return d, nil
	}
	// a nozzle names its fuelling point only when no id was given
	// (get_price and get_totals payloads carry only the nozzle); an
	// explicit but unknown id stays not_found
	if id == "" && probe.Nozzle != "" {
		for _, m := range s.fps {
			if m.NozzleID() == probe.Nozzle {
				return s.dispenser[m.ID()], nil
			}
		}
	}
	if len(s.fps) == 1 {
		return s.dispenser[s.fps[0].ID()], nil
	}
	return nil, nil
}

// dispenserTypeKnown reports whether the type belongs to the
// dispenser request table (types outside it answer unknown_type even
// when no dispenser can be resolved).
func dispenserTypeKnown(t string) bool {
	switch t {
	case "request.get_status", "request.authorise", "request.preset",
		"request.stop", "request.lock", "request.unlock", "request.clear",
		"request.nozzle_up", "request.nozzle_down", "request.set_price",
		"request.get_price", "request.get_totals":
		return true
	}
	return false
}

func (s *Station) dispatchDispenser(env contract.Envelope) (contract.Envelope, []contract.Envelope) {
	// set_price targets the station's product: PriceData carries
	// no fuelling point, so it must not need one
	if env.Type == "request.set_price" {
		var r contract.PriceData
		if json.Unmarshal(env.Data, &r) != nil {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		if err := s.core.SetPrice(r.ProductID, r.UnitPriceMinor); err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, contract.AcceptedResult{Accepted: true}), nil
	}
	d, dispErr := s.dispOf(env)
	if dispErr != nil {
		return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
	}
	if d == nil && dispenserTypeKnown(env.Type) {
		return s.wireErrFrame(env.ID, &core.Error{Code: contract.CodeNotFound, Message: "unknown fuelling point or dispenser"}), nil
	}
	decode := func(into any) bool { return json.Unmarshal(env.Data, into) == nil }
	switch env.Type {
	case "request.get_status":
		var r contract.DispenserRef
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		return s.okFrame(env.ID, d.GetStatus()), nil
	case "request.authorise":
		var r contract.AuthoriseData
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		res, err := d.Authorise(r)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), s.drainDispenser(d)
	case "request.preset":
		var r contract.PresetData
		if !decode(&r) || r.Preset == nil {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "preset needs a preset"), nil
		}
		res, err := d.UpdatePreset(*r.Preset)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), s.drainDispenser(d)
	case "request.stop":
		return s.dispPointOp(env, func(d *dispenser.Dispenser) (contract.AcceptedResult, error) { return d.Stop() })
	case "request.lock":
		return s.dispPointOp(env, func(d *dispenser.Dispenser) (contract.AcceptedResult, error) { return d.Lock() })
	case "request.unlock":
		return s.dispPointOp(env, func(d *dispenser.Dispenser) (contract.AcceptedResult, error) { return d.Unlock() })
	case "request.clear":
		return s.dispPointOp(env, func(d *dispenser.Dispenser) (contract.AcceptedResult, error) { return d.Clear() })
	case "request.nozzle_up":
		return s.dispPointOp(env, func(d *dispenser.Dispenser) (contract.AcceptedResult, error) {
			d.NozzleUp()
			return contract.AcceptedResult{Accepted: true}, nil
		})
	case "request.nozzle_down":
		return s.dispPointOp(env, func(d *dispenser.Dispenser) (contract.AcceptedResult, error) {
			d.NozzleDown()
			return contract.AcceptedResult{Accepted: true}, nil
		})
	case "request.get_price":
		var r contract.NozzleRef
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		res, err := d.GetPrice(r.Nozzle)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), nil
	case "request.get_totals":
		var r contract.TotalsQuery
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		res, err := d.GetTotals(r.Nozzle)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), nil
	default:
		return s.errorFrame(env.ID, contract.CodeUnknownType, "no such request type on the dispenser"), nil
	}
}

func (s *Station) dispPointOp(env contract.Envelope, op func(*dispenser.Dispenser) (contract.AcceptedResult, error)) (contract.Envelope, []contract.Envelope) {
	var r contract.FpRef
	if err := json.Unmarshal(env.Data, &r); err != nil || s.dispenser[r.FuellingPoint] == nil {
		return s.errorFrame(env.ID, contract.CodeBadRequest, "unknown dispenser"), nil
	}
	d := s.dispenser[r.FuellingPoint]
	res, err := op(d)
	if err != nil {
		return s.wireErrFrame(env.ID, err), nil
	}
	return s.okFrame(env.ID, res), s.drainDispenser(d)
}

func (s *Station) drainDispenser(d *dispenser.Dispenser) []contract.Envelope { return d.TakeEvents() }

// Dispense runs one dispenser-contract envelope in-process with a
// connection memory (the replay engine's entry point). The order is
// the live path's order: version gate, then idempotency lookup, then
// dispatch; a duplicate id returns the stored response verbatim and
// the replay engine stamps the transport seq itself (recording.go).
func (s *Station) Dispense(env contract.Envelope, mem *server.ConnMemory) (*contract.Envelope, []contract.Envelope) {
	if env.V != 1 {
		resp := s.errorFrame(env.ID, contract.CodeUnsupportedVersion, "contract version is 1")
		return &resp, nil
	}
	if env.ID != "" {
		if stored, ok := mem.Lookup(env.ID); ok {
			return &stored, nil
		}
	}
	resp, events := s.dispatchDispenser(env)
	if env.ID != "" {
		mem.Store(env.ID, resp)
	}
	return &resp, events
}

// Pay runs one payment-contract envelope in-process (replay), with
// the same gate, lookup and dispatch order as Dispense.
func (s *Station) Pay(env contract.Envelope, mem *server.ConnMemory) (*contract.Envelope, []contract.Envelope) {
	if env.V != 1 {
		resp := s.errorFrame(env.ID, contract.CodeUnsupportedVersion, "contract version is 1")
		return &resp, nil
	}
	if env.ID != "" {
		if stored, ok := mem.Lookup(env.ID); ok {
			return &stored, nil
		}
	}
	resp, events := s.dispatchPayment(env)
	if env.ID != "" {
		mem.Store(env.ID, resp)
	}
	return &resp, events
}

func (s *Station) dispatchPayment(env contract.Envelope) (contract.Envelope, []contract.Envelope) {
	decode := func(into any) bool { return json.Unmarshal(env.Data, into) == nil }
	switch env.Type {
	case "request.sale":
		var r contract.SaleData
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		res, err := s.term.Sale(r)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), s.term.TakeEvents()
	case "request.status":
		var r contract.ReferenceQuery
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		res, err := s.term.Status(r.Reference)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), nil
	case "request.reversal":
		var r contract.ReferenceQuery
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		res, err := s.term.Reversal(r.Reference)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), s.term.TakeEvents()
	case "request.qr_present":
		var r contract.QRPresentData
		if !decode(&r) {
			return s.errorFrame(env.ID, contract.CodeBadRequest, "malformed"), nil
		}
		res, err := s.term.QRPresent(r)
		if err != nil {
			return s.wireErrFrame(env.ID, err), nil
		}
		return s.okFrame(env.ID, res), s.term.TakeEvents()
	default:
		return s.errorFrame(env.ID, contract.CodeUnknownType, "no such request type on the payment terminal"), nil
	}
}

// acceptPrinter serves the raw ESC/POS listener with the
// per-listener connection cap: a connection past the cap is
// accepted, closed at once, sent no bytes and counted.
func (s *Station) acceptPrinter(l net.Listener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		if s.printConns.count() >= server.MaxConns {
			conn.Close()
			s.m.shedConn("printer")
			s.log.Log("warn", "connection_shed", map[string]any{"listener": "printer"})
			continue
		}
		c := newDevConn(conn, nil)
		s.printConns.add(c)
		go func() {
			defer func() {
				conn.Close()
				s.printConns.remove(c)
			}()
			buf := make([]byte, 4096)
			for {
				n, err := conn.Read(buf)
				if n > 0 {
					data := make([]byte, n)
					copy(data, buf[:n])
					closed, oversized := s.printer.Write(data)
					if s.rec != nil {
						s.rec.raw("printer_in", "printer", c.ID(), data)
						for _, rc := range closed {
							s.rec.receipt("printer", c.ID(), rc)
						}
					}
					if oversized {
						// the line cap: drop the feeding
						// connection and count the anomaly
						s.m.oversized("printer")
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
	}
}

// armFlowTicker drives the 100 ms flow ticks in fuelling-point order.
func (s *Station) armFlowTicker() {
	s.engineMu.Lock()
	now := s.clk.Nanos()
	if s.flowNext == 0 {
		s.flowNext = now + 100000000
	}
	due := s.flowNext
	s.engineMu.Unlock()
	s.schedule(due, func() {
		for _, d := range s.sortedDispensers() {
			d.FlowTick()
		}
		s.drainEngines()
		s.engineMu.Lock()
		s.flowNext = s.clk.Nanos() + 100000000
		s.engineMu.Unlock()
		s.armFlowTicker()
	})
}

func (s *Station) sortedDispensers() []*dispenser.Dispenser {
	ids := make([]string, 0, len(s.dispenser))
	for id := range s.dispenser {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*dispenser.Dispenser, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.dispenser[id])
	}
	return out
}

// armGaugeTicker samples core stock into the gauge every 5000 ms.
func (s *Station) armGaugeTicker() {
	s.engineMu.Lock()
	now := s.clk.Nanos()
	if s.gaugeNext == 0 {
		s.gaugeNext = now + 5000000000
	}
	due := s.gaugeNext
	s.engineMu.Unlock()
	s.schedule(due, func() {
		s.sampleGauge()
		s.engineMu.Lock()
		s.gaugeNext = s.clk.Nanos() + 5000000000
		s.engineMu.Unlock()
		s.armGaugeTicker()
	})
}

func (s *Station) schedule(due int64, fn func()) {
	delay := due - s.clk.Nanos()
	if delay < 0 {
		delay = 0
	}
	s.clk.After(time.Duration(delay), fn)
}

func (s *Station) sampleGauge() {
	s.faultsMu.Lock()
	stale := s.faults["gauge_stale"]
	s.faultsMu.Unlock()
	if stale {
		return
	}
	s.gaugeMu.Lock()
	defer s.gaugeMu.Unlock()
	for _, t := range s.doc.Tanks {
		s.gauge[t.ID] = oracle.Reading{VolumeML: s.core.Stock(t.ID), Ts: s.now()}
	}
}

// setSpeed stores the wall-driver multiplier (the control plane writes
// it while the wall driver reads it).
func (s *Station) setSpeed(v float64) {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	s.speed = v
}

// speedValue is the current wall-driver multiplier.
func (s *Station) speedValue() float64 {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	return s.speed
}

// wallDriver advances the clock in real time (real mode).
func (s *Station) wallDriver(ctx context.Context) {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = s.clk.Advance(time.Duration(10 * float64(time.Millisecond) * s.speedValue()))
		}
	}
}

// StartScenario arms the steps of a built-in scenario from now.
func (s *Station) StartScenario(name string) error {
	var raw []byte
	switch name {
	case "golden":
		raw = assets.Golden
	default:
		b, err := os.ReadFile(name)
		if err != nil {
			return &core.Error{Code: contract.CodeNotFound, Message: "unknown scenario " + name}
		}
		raw = b
	}
	var sc contract.Scenario
	if err := json.Unmarshal(raw, &sc); err != nil {
		return &core.Error{Code: contract.CodeBadRequest, Message: "scenario decode: " + err.Error()}
	}
	s.scenarioMu.Lock()
	s.scenario = sc
	s.scenarioStart = s.clk.Nanos()
	s.scenarioNext = 0
	s.scenarioMu.Unlock()
	s.log.Log("info", "scenario_started", map[string]any{"name": name})
	s.armScenarioSteps()
	return nil
}

func (s *Station) cancelScenario() {
	s.scenarioMu.Lock()
	cancels := s.scenarioCancels
	s.scenarioCancels = nil
	s.scenarioMu.Unlock()
	for _, c := range cancels {
		c()
	}
}

func (s *Station) armScenarioSteps() {
	s.cancelScenario()
	s.scenarioMu.Lock()
	start := s.scenarioStart
	steps := s.scenario.Steps
	first := s.scenarioNext
	var cancels []func()
	for i := first; i < len(steps); i++ {
		i := i
		due := start + steps[i].AtMS*int64(time.Millisecond)
		if due < s.clk.Nanos() {
			due = s.clk.Nanos()
		}
		delay := due - s.clk.Nanos()
		cancel := s.clk.After(time.Duration(delay), func() {
			s.runScenarioStep(i)
		})
		cancels = append(cancels, cancel)
	}
	s.scenarioCancels = cancels
	s.scenarioMu.Unlock()
}

func (s *Station) runScenarioStep(i int) {
	s.scenarioMu.Lock()
	s.scenarioNext = i + 1
	s.scenarioMu.Unlock()
	if i < len(s.scenario.Steps) {
		_ = s.ApplyAction(s.scenario.Steps[i].Action)
	}
}

// Snapshot captures the full state under a fresh id.
func (s *Station) Snapshot(name string) contract.Snapshot {
	state := s.captureState()
	id := fmt.Sprintf("snap-%d", len(s.snapOrder)+1)
	meta := contract.Snapshot{ID: id, Name: name, Ts: s.now(), ClockNanos: s.clk.Nanos()}
	s.snapshotMu.Lock()
	s.snapshots[id] = snapshotEntry{meta: meta, state: state}
	s.snapOrder = append(s.snapOrder, id)
	s.snapshotMu.Unlock()
	s.log.Log("info", "snapshot_created", map[string]any{"id": id, "name": name})
	return meta
}

// Snapshots lists the snapshots taken so far.
func (s *Station) Snapshots() []contract.Snapshot {
	s.snapshotMu.Lock()
	defer s.snapshotMu.Unlock()
	out := []contract.Snapshot{}
	for _, id := range s.snapOrder {
		out = append(out, s.snapshots[id].meta)
	}
	return out
}

type snapshotState struct {
	ClockNanos     int64                     `json:"clock_nanos"`
	RngState       uint64                    `json:"rng_state"`
	Core           core.CoreState            `json:"core"`
	FPs            []fp.Exported             `json:"fps"`
	Payment        payment.Exported          `json:"payment"`
	Printer        printer.Counters          `json:"printer"`
	Seq            int64                     `json:"seq"`
	FCCSeq         int64                     `json:"fcc_seq"`
	FlowNext       int64                     `json:"flow_next"`
	GaugeNext      int64                     `json:"gauge_next"`
	Scenario       string                    `json:"scenario"`
	ScenarioStart  int64                     `json:"scenario_start"`
	ScenarioNext   int                       `json:"scenario_next"`
	Faults         map[string]bool           `json:"faults"`
	Gauge          map[string]oracle.Reading `json:"gauge"`
	GaugeAlarms    *atg.AlarmSnapshot        `json:"gauge_alarms,omitempty"`
	PrinterOffline bool                      `json:"printer_offline"`
}

// SnapshotState captures the full station state as canonical JSON.
func (s *Station) SnapshotState() []byte {
	return s.captureState()
}

func (s *Station) captureState() []byte {
	// the scenario fields are written under scenarioMu (the driver
	// and the restore); reading them without the lock raced those
	// writers, which the race detector flags as soon as a snapshot
	// overlaps a scenario step
	s.scenarioMu.Lock()
	scenarioName := s.scenario.Name
	scenarioStart := s.scenarioStart
	scenarioNext := s.scenarioNext
	s.scenarioMu.Unlock()
	state := snapshotState{
		ClockNanos:    s.clk.Nanos(),
		RngState:      s.clk.Rng().State(),
		Core:          s.core.State(),
		Payment:       s.term.Export(),
		Printer:       s.printer.ExportCounters(),
		Scenario:      scenarioName,
		ScenarioStart: scenarioStart,
		ScenarioNext:  scenarioNext,
		Faults:        map[string]bool{},
		Gauge:         map[string]oracle.Reading{},
	}
	s.engineMu.Lock()
	state.FlowNext = s.flowNext
	state.GaugeNext = s.gaugeNext
	s.engineMu.Unlock()
	state.Seq = s.currentSeq()
	state.FCCSeq = s.fccSvc.SeqSnapshot()
	for _, m := range s.fps {
		state.FPs = append(state.FPs, m.Export())
	}
	s.faultsMu.Lock()
	for k, v := range s.faults {
		state.Faults[k] = v
	}
	state.PrinterOffline = s.faults["printer_offline"]
	s.faultsMu.Unlock()
	s.gaugeMu.Lock()
	for k, v := range s.gauge {
		state.Gauge[k] = v
	}
	s.gaugeMu.Unlock()
	al := s.atg.ExportAlarms()
	state.GaugeAlarms = &al
	b, _ := json.Marshal(state)
	return b
}

func (s *Station) currentSeq() int64 {
	s.seqMu.Lock()
	defer s.seqMu.Unlock()
	return s.seq
}

// Restore brings a snapshot back: state, timers, faults, listeners.
func (s *Station) Restore(id string) error {
	s.snapshotMu.Lock()
	entry, ok := s.snapshots[id]
	s.snapshotMu.Unlock()
	if !ok {
		return &core.Error{Code: contract.CodeNotFound, Message: "unknown snapshot " + id}
	}
	s.restoreState(entry.state)
	s.log.Log("info", "station_restored", map[string]any{"snapshot": id})
	return nil
}

// ResetInitial restores the state captured at boot.
func (s *Station) ResetInitial() error {
	if s.initial == nil {
		return &core.Error{Code: contract.CodeBadRequest, Message: "the station has not started"}
	}
	s.restoreState(s.initial)
	s.log.Log("info", "station_restored", map[string]any{"snapshot": "initial"})
	return nil
}

func (s *Station) restoreState(raw []byte) {
	var state snapshotState
	if err := json.Unmarshal(raw, &state); err != nil {
		return
	}
	s.cancelScenario()
	s.clk.Restore(state.ClockNanos, state.RngState)
	s.core.SetState(state.Core)
	// the rewound timeline reuses transaction numbers, so the fleet
	// controller's buffer must not keep the abandoned timeline's
	// transactions: the dedupe would swallow the reused numbers
	s.fscCtrl.Reset()
	for _, m := range s.fps {
		for _, e := range state.FPs {
			if e.ID == m.ID() {
				m.Import(e)
			}
		}
	}
	s.term.Import(state.Payment)
	s.printer.ImportCounters(state.Printer)
	s.fccSvc.SetSeq(state.FCCSeq)
	s.seqMu.Lock()
	s.seq = state.Seq
	s.seqMu.Unlock()
	s.engineMu.Lock()
	s.flowNext = state.FlowNext
	s.gaugeNext = state.GaugeNext
	s.engineMu.Unlock()
	s.gaugeMu.Lock()
	s.gauge = map[string]oracle.Reading{}
	for k, v := range state.Gauge {
		s.gauge[k] = v
	}
	s.gaugeMu.Unlock()
	s.atg.ImportAlarms(state.GaugeAlarms)
	// faults: reconcile the printer listener and the mute flag
	s.faultsMu.Lock()
	wasPrinterOffline := s.faults["printer_offline"]
	s.faults = map[string]bool{}
	for k, v := range state.Faults {
		s.faults[k] = v
	}
	// read the reconciled values under the same lock: reading them
	// after the unlock raced SetFault's writes
	fccMute := s.faults["fcc_mute"]
	printerOffline := s.faults["printer_offline"]
	s.faultsMu.Unlock()
	s.fccSvc.SetMute(fccMute)
	if !printerOffline && wasPrinterOffline {
		s.reopenPrinter()
	}
	// scenario: re-arm the remaining steps
	if state.Scenario != "" {
		s.scenarioMu.Lock()
		s.scenarioStart = state.ScenarioStart
		s.scenarioNext = state.ScenarioNext
		name := state.Scenario
		s.scenarioMu.Unlock()
		if name == "golden" {
			_ = json.Unmarshal(assets.Golden, &s.scenario)
		}
		s.armScenarioSteps()
	}
	// tickers re-arm at their recorded next dues
	s.armFlowTicker()
	s.armGaugeTicker()
}

// SetEngineCapture collects the dispenser and payment surface copies
// of drained events (the replay engine's produced outputs).
func (s *Station) SetEngineCapture(fn func(surface string, env contract.Envelope)) {
	s.engineCapture = fn
}

// drainEngines moves every queued machine, core and terminal event to
// its subscribers: fuelling-point events to the fcc sinks, transaction
// and alarm events also to the dispenser surfaces, core alarms as
// event.alarm on the controller and dispenser surfaces, payment
// events to the payment surfaces. It runs after flow ticks, control
// actions and scenario steps.
func (s *Station) drainEngines() {
	for _, d := range s.sortedDispensers() {
		for _, ev := range d.Machine().TakeEvents() {
			s.fccSvc.EmitEvent(ev)
			if ev.Type == "event.transaction" || ev.Type == "event.alarm" {
				out := ev
				s.stamp(&out)
				if s.engineCapture != nil {
					s.engineCapture("disp_out", out)
				}
				if s.rec != nil {
					// one record per event the surface emitted (not
					// per subscriber: the replay compares one copy)
					s.rec.frame("disp_out", "dispenser", 0, out)
				}
				s.broadcastDevice(&s.dispConns, "dispenser", out)
			}
		}
	}
	for _, al := range s.core.TakeAlarms() {
		ev := s.machineEvent("event.alarm", al)
		s.fccSvc.EmitEvent(ev)
		out := ev
		s.stamp(&out)
		if s.engineCapture != nil {
			s.engineCapture("disp_out", out)
		}
		if s.rec != nil {
			s.rec.frame("disp_out", "dispenser", 0, out)
		}
		s.broadcastDevice(&s.dispConns, "dispenser", out)
	}
	for _, ev := range s.term.TakeEvents() {
		out := ev
		s.stamp(&out)
		if s.engineCapture != nil {
			s.engineCapture("pay_out", out)
		}
		if s.rec != nil {
			s.rec.frame("pay_out", "payment", 0, out)
		}
		s.broadcastDevice(&s.payConns, "payment", out)
	}
}

// ApplyAction runs one control-plane action.
func (s *Station) ApplyAction(a contract.Action) error {
	err := s.applyAction(a)
	s.drainEngines()
	return err
}

// authorise runs the fuelling point authorisation: the body of the
// control plane authorise action, shared verbatim with the FSC SET
// PUMP ON route (which passes an empty nozzle for the machine's own
// nozzle). It never runs the action switch.
func (s *Station) authorise(fuellingPoint, nozzleID string, preset contract.Preset, userID string) error {
	m := s.byFp[fuellingPoint]
	if m == nil {
		return &core.Error{Code: contract.CodeBadRequest, Message: "unknown fuelling point " + fuellingPoint}
	}
	_, err := m.Authorise(nozzleID, preset, userID)
	return err
}

func (s *Station) applyAction(a contract.Action) error {
	switch a.Type {
	case "authorise", "preset", "stop", "lock", "unlock", "clear", "nozzle_up", "nozzle_down", "keypad_preset", "tag_read", "fill_zero", "set_fill_mode":
		m := s.byFp[a.FuellingPoint]
		if m == nil {
			return &core.Error{Code: contract.CodeBadRequest, Message: "unknown fuelling point " + a.FuellingPoint}
		}
		switch a.Type {
		case "authorise":
			preset := contract.Preset{Kind: "none"}
			if a.Preset != nil {
				preset = *a.Preset
			}
			return s.authorise(a.FuellingPoint, a.Nozzle, preset, a.UserID)
		case "preset":
			preset := contract.Preset{Kind: "none"}
			if a.Preset != nil {
				preset = *a.Preset
			}
			_, err := m.UpdatePreset(preset)
			return err
		case "stop":
			_, err := m.Stop()
			return err
		case "lock":
			_, err := m.Lock()
			return err
		case "unlock":
			_, err := m.Unlock()
			return err
		case "clear":
			_, err := m.Clear()
			return err
		case "nozzle_up":
			m.NozzleUp()
		case "nozzle_down":
			m.NozzleDown()
		case "keypad_preset":
			if a.VolumeML == nil {
				return &core.Error{Code: contract.CodeBadRequest, Message: "keypad_preset needs volume_ml"}
			}
			m.KeypadPreset(*a.VolumeML)
		case "tag_read":
			m.TagRead(a.Tag)
		case "fill_zero":
			m.FillZero()
		case "set_fill_mode":
			if a.Mode != "realtime" && a.Mode != "instant" {
				return &core.Error{Code: contract.CodeBadRequest, Message: "mode must be realtime or instant"}
			}
			for _, mm := range s.fps {
				mm.SetFillMode(a.Mode)
			}
		}
		return nil
	case "card_inserted":
		return s.term.CardInserted(a.Reference)
	case "payment_outcome":
		return s.term.SetOutcome(a.Reference, a.Outcome)
	case "qr_scan":
		return s.term.QRScan(a.Reference)
	case "delivery":
		if a.Tank == "" || a.VolumeML == nil {
			return &core.Error{Code: contract.CodeBadRequest, Message: "delivery needs tank and volume_ml"}
		}
		return s.core.Deliver(a.Tank, *a.VolumeML)
	case "set_price":
		if a.ProductID == "" || a.UnitPriceMinor == nil {
			return &core.Error{Code: contract.CodeBadRequest, Message: "set_price needs product_id and unit_price_minor"}
		}
		return s.core.SetPrice(a.ProductID, *a.UnitPriceMinor)
	default:
		return &core.Error{Code: contract.CodeBadRequest, Message: "unknown action type " + a.Type}
	}
}

// DeviceMessage reports whether a type belongs to a device interface
// (never a control action).
func deviceMessage(t string) bool {
	return strings.HasPrefix(t, "request.") || strings.HasPrefix(t, "event.") || t == "response"
}

// Faults lists the fault states.
func (s *Station) Faults() map[string]bool {
	s.faultsMu.Lock()
	defer s.faultsMu.Unlock()
	out := map[string]bool{"fcc_mute": false, "printer_offline": false, "gauge_stale": false}
	for k, v := range s.faults {
		out[k] = v
	}
	return out
}

// SetFault applies one fault.
func (s *Station) SetFault(kind string, on bool) error {
	if kind != "fcc_mute" && kind != "printer_offline" && kind != "gauge_stale" {
		return &core.Error{Code: contract.CodeBadRequest, Message: "unknown fault " + kind}
	}
	s.faultsMu.Lock()
	s.faults[kind] = on
	s.faultsMu.Unlock()
	s.log.Log("info", "fault_set", map[string]any{"fault": kind, "on": on})
	switch kind {
	case "fcc_mute":
		s.fccSvc.SetMute(on)
	case "printer_offline":
		if on {
			s.listenersMu.Lock()
			l, open := s.listeners["printer"]
			if open {
				delete(s.listeners, "printer")
			}
			s.listenersMu.Unlock()
			if open {
				l.Close()
			}
		} else {
			s.reopenPrinter()
		}
	}
	return nil
}

// OracleReport reconciles the tanks against the gauge.
func (s *Station) OracleReport() contract.OracleReport {
	s.gaugeMu.Lock()
	gauge := map[string]oracle.Reading{}
	for k, v := range s.gauge {
		gauge[k] = v
	}
	s.gaugeMu.Unlock()
	return oracle.Report(s.core.Ledger(), gauge, s.clk.Nanos(), s.clk.Epoch())
}

// DataDir is the configured data directory.
func (s *Station) DataDir() string { return s.o.DataDir }

// NextSeq allocates the next station wide sequence number (the replay
// engine uses it to mirror delivery-order stamping).
func (s *Station) NextSeq() int64 { return s.nextSeq() }
