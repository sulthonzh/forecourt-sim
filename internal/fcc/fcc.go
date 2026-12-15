// SPDX-License-Identifier: Apache-2.0
package fcc

import (
	"encoding/json"
	"net"
	"sync"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
	"github.com/sulthonzh/forecourt-sim/internal/fp"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// Service is the controller service. It dispatches request messages
// onto the fuelling-point machines and the core, answers responses,
// broadcasts events to every subscriber with the station wide seq, and
// keeps one request-id memory per connection for idempotency.
type Service struct {
	st      *core.Station
	clk     *clock.Clock
	byFP    map[string]*fp.Machine
	order   []*fp.Machine
	mu      sync.Mutex
	seq     int64
	mute    bool
	hooks   Hooks
	capture func(contract.Envelope)
	sinks   map[int64]*tcpSink
	// sinksClosed is armed by CloseSubscribers: a connection
	// registering after the sweep closes itself, so no accepted
	// connection outlives the shutdown.
	sinksClosed bool
	nextSink    int64
}

// tcpSink is one subscriber connection with its mute queue (bounded at
// 4096 frames, oldest dropped).
type tcpSink struct {
	conn  server.Conn
	mu    sync.Mutex
	queue []contract.Envelope
}

const muteQueueCap = 4096

// NewService assembles the service over a core and its machines.
func NewService(st *core.Station, clk *clock.Clock, machines []*fp.Machine) *Service {
	s := &Service{
		st:    st,
		clk:   clk,
		byFP:  map[string]*fp.Machine{},
		sinks: map[int64]*tcpSink{},
	}
	for _, m := range machines {
		s.byFP[m.ID()] = m
		s.order = append(s.order, m)
	}
	return s
}

// Machine returns one fuelling-point machine (control actions, app).
func (s *Service) Machine(fuellingPoint string) *fp.Machine { return s.byFP[fuellingPoint] }

// Machines lists them in fuelling-point order.
func (s *Service) Machines() []*fp.Machine { return s.order }

func (s *Service) now() string { return s.clk.Now().UTC().Format(contract.TsLayout) }

func (s *Service) stamp(env *contract.Envelope) {
	s.mu.Lock()
	s.seq++
	env.Seq = s.seq
	s.mu.Unlock()
}

// SetMute turns the fcc_mute fault on or off; clearing it flushes the
// queued frames of every connection in order.
func (s *Service) SetMute(on bool) {
	s.mu.Lock()
	was := s.mute
	s.mute = on
	type pending struct {
		conn   server.Conn
		frames []contract.Envelope
	}
	var flushes []pending
	if was && !on {
		for _, sink := range s.sinks {
			sink.mu.Lock()
			if len(sink.queue) > 0 {
				flushes = append(flushes, pending{conn: sink.conn, frames: sink.queue})
				sink.queue = nil
			}
			sink.mu.Unlock()
		}
	}
	s.mu.Unlock()
	for _, p := range flushes {
		for _, f := range p.frames {
			if err := p.conn.WriteFrame(f); err != nil {
				break
			}
		}
	}
}

// Muted reports the fault state.
func (s *Service) Muted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mute
}

// CloseSubscribers closes every subscriber connection. The shutdown
// path calls it: a station whose Serve returned must have closed
// every connection it accepted, so an embedder that cancels the
// context does not inherit open sockets. Connections registering
// after the sweep close themselves in registerSink.
func (s *Service) CloseSubscribers() {
	s.mu.Lock()
	s.sinksClosed = true
	sinks := make([]*tcpSink, 0, len(s.sinks))
	for _, sink := range s.sinks {
		sinks = append(sinks, sink)
	}
	s.sinks = map[int64]*tcpSink{}
	s.mu.Unlock()
	for _, sink := range sinks {
		_ = sink.conn.Close()
	}
}

// SubscriberCount is the number of registered subscriber connections
// (tests synchronize on it: a dial returns before Accept registers).
func (s *Service) SubscriberCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sinks)
}

func (s *Service) errorResp(id, code, msg string) *contract.Envelope {
	data, _ := json.Marshal(contract.ResponseData{
		OK:    false,
		Error: &contract.Error{Code: code, Message: msg},
	})
	return &contract.Envelope{V: 1, Type: "response", ID: id, Ts: s.now(), Data: data}
}

func okResp(id string, result any) *contract.Envelope {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil
	}
	data, _ := json.Marshal(contract.ResponseData{OK: true, Result: raw})
	return &contract.Envelope{V: 1, Type: "response", ID: id, Ts: "", Data: data}
}

// Hooks observe wire frames and emitted outputs (the transcript
// recorder); all three may be nil.
type Hooks struct {
	OnIn  func(connID int64, env contract.Envelope)
	OnOut func(connID int64, env contract.Envelope)
	// OnEmit fires once per emitted output: once per response in
	// writeTo (the response has exactly one connection) and once
	// per event at the top of emitToSinks, before the
	// per-connection fan-out. The recorder writes one fcc_out
	// record per emission through it, independent of connection
	// count.
	OnEmit func(env contract.Envelope)
	// OnMuteDrop fires when the mute queue passes its cap and the
	// oldest frame drops, at both drop sites (the event fan-out and
	// the response queue).
	OnMuteDrop func()
}

// SetHooks installs frame observers.
func (s *Service) SetHooks(h Hooks) {
	s.mu.Lock()
	s.hooks = h
	s.mu.Unlock()
}

// Handle processes one envelope. With a nil conn it is the in-process
// entry (tests, replay) and returns the response; with a conn it
// writes the response itself (mute aware) and returns nil. Events fan
// out to every subscriber sink in both cases.
func (s *Service) Handle(conn server.Conn, env contract.Envelope, mem *server.ConnMemory) (*contract.Envelope, error) {
	s.mu.Lock()
	hooks := s.hooks
	s.mu.Unlock()
	if conn != nil && hooks.OnIn != nil {
		hooks.OnIn(conn.ID(), env)
	}
	resp, events := s.process(mem, env)
	// the response leaves first (its seq is lower), then the events
	if conn != nil {
		s.writeTo(conn, *resp)
	}
	for _, ev := range events {
		s.emitToSinks(ev)
	}
	if conn == nil {
		return resp, nil
	}
	return nil, nil
}

// writeTo writes one frame to a connection, queueing while muted.
func (s *Service) writeTo(conn server.Conn, env contract.Envelope) {
	s.mu.Lock()
	hooks := s.hooks
	s.mu.Unlock()
	// OnEmit records the emission (once: this response's only
	// connection is this one) before the hand-off.
	if hooks.OnEmit != nil {
		hooks.OnEmit(env)
	}
	// OnOut (and the station's out counter) fires at hand-off, before
	// the mute queue and the write; see docs/contract/control.md.
	if hooks.OnOut != nil {
		hooks.OnOut(conn.ID(), env)
	}
	if s.Muted() {
		s.queueFor(conn, env)
		return
	}
	_ = conn.WriteFrame(env)
}

// emitToSinks fans one event out to every subscriber sink.
func (s *Service) emitToSinks(env contract.Envelope) {
	s.mu.Lock()
	muted := s.mute
	hooks := s.hooks
	sinks := make([]*tcpSink, 0, len(s.sinks))
	for _, sink := range s.sinks {
		sinks = append(sinks, sink)
	}
	s.mu.Unlock()
	// OnEmit records the emission once, before the per-connection
	// fan-out: every dispatch event (Handle) and every out-of-band
	// event (EmitEvent) passes through here exactly once.
	if hooks.OnEmit != nil {
		hooks.OnEmit(env)
	}
	for _, sink := range sinks {
		if hooks.OnOut != nil {
			hooks.OnOut(sink.conn.ID(), env)
		}
		if muted {
			sink.mu.Lock()
			sink.queue = append(sink.queue, env)
			if len(sink.queue) > muteQueueCap {
				sink.queue = sink.queue[1:]
				if hooks.OnMuteDrop != nil {
					hooks.OnMuteDrop()
				}
			}
			sink.mu.Unlock()
			continue
		}
		_ = sink.conn.WriteFrame(env)
	}
}

func (s *Service) sinkFor(conn server.Conn) *tcpSink {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sinks[conn.ID()]
}

func (s *Service) queueFor(conn server.Conn, env contract.Envelope) {
	s.mu.Lock()
	hooks := s.hooks
	s.mu.Unlock()
	sink := s.sinkFor(conn)
	if sink == nil {
		return
	}
	sink.mu.Lock()
	sink.queue = append(sink.queue, env)
	if len(sink.queue) > muteQueueCap {
		sink.queue = sink.queue[1:]
		if hooks.OnMuteDrop != nil {
			hooks.OnMuteDrop()
		}
	}
	sink.mu.Unlock()
}

// process dispatches one envelope: version gate, duplicate id
// idempotency, dispatch table, error mapping. Responses and events
// are stamped (seq, ts) here, before the response is stored, so a
// duplicate re-sends the original bytes verbatim.
func (s *Service) process(mem *server.ConnMemory, env contract.Envelope) (*contract.Envelope, []contract.Envelope) {
	if env.V != 1 {
		resp := s.errorResp(env.ID, contract.CodeUnsupportedVersion, "contract version is 1")
		resp.Ts = s.now()
		s.stamp(resp)
		return resp, nil
	}
	if env.ID != "" {
		if stored, ok := mem.Lookup(env.ID); ok {
			stored := stored
			return &stored, nil
		}
	}
	resp, events := s.dispatch(env)
	if resp.ID == "" {
		resp.ID = env.ID
	}
	if resp.Ts == "" {
		resp.Ts = s.now()
	}
	s.stamp(resp)
	for i := range events {
		s.stamp(&events[i])
	}
	if env.ID != "" {
		mem.Store(env.ID, *resp)
	}
	return resp, events
}

func decodeData(raw json.RawMessage, into any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, into)
}

// dispatch maps the request table onto machines and core; it returns
// the response (seq and ts still unstamped) and the machine events.
func (s *Service) dispatch(env contract.Envelope) (*contract.Envelope, []contract.Envelope) {
	switch env.Type {
	case "request.get_station":
		return okResp(env.ID, s.st.Doc()), nil
	case "request.get_fp":
		var r contract.FpRef
		if err := decodeData(env.Data, &r); err != nil || s.byFP[r.FuellingPoint] == nil {
			return s.errorResp(env.ID, contract.CodeBadRequest, "unknown fuelling point"), nil
		}
		resp := okResp(env.ID, s.byFP[r.FuellingPoint].Status())
		events := s.drain(r.FuellingPoint)
		return resp, events
	case "request.authorise":
		var r contract.AuthoriseData
		if err := decodeData(env.Data, &r); err != nil || s.byFP[r.FuellingPoint] == nil {
			return s.errorResp(env.ID, contract.CodeBadRequest, "unknown fuelling point"), nil
		}
		preset := contract.Preset{Kind: "none"}
		if r.Preset != nil {
			preset = *r.Preset
		}
		res, err := s.byFP[r.FuellingPoint].Authorise(r.Nozzle, preset, r.UserID)
		if err != nil {
			return s.wireError(env.ID, err), s.drain(r.FuellingPoint)
		}
		return okResp(env.ID, res), s.drain(r.FuellingPoint)
	case "request.preset":
		var r contract.PresetData
		if err := decodeData(env.Data, &r); err != nil || s.byFP[r.FuellingPoint] == nil || r.Preset == nil {
			return s.errorResp(env.ID, contract.CodeBadRequest, "preset needs a fuelling point and a preset"), nil
		}
		res, err := s.byFP[r.FuellingPoint].UpdatePreset(*r.Preset)
		if err != nil {
			return s.wireError(env.ID, err), s.drain(r.FuellingPoint)
		}
		return okResp(env.ID, res), s.drain(r.FuellingPoint)
	case "request.stop":
		return s.simplePointOp(env, func(m *fp.Machine) (contract.AcceptedResult, error) { return m.Stop() })
	case "request.lock":
		return s.simplePointOp(env, func(m *fp.Machine) (contract.AcceptedResult, error) { return m.Lock() })
	case "request.unlock":
		return s.simplePointOp(env, func(m *fp.Machine) (contract.AcceptedResult, error) { return m.Unlock() })
	case "request.clear":
		return s.simplePointOp(env, func(m *fp.Machine) (contract.AcceptedResult, error) { return m.Clear() })
	case "request.nozzle_up":
		return s.simplePointOp(env, func(m *fp.Machine) (contract.AcceptedResult, error) {
			m.NozzleUp()
			return contract.AcceptedResult{Accepted: true}, nil
		})
	case "request.nozzle_down":
		return s.simplePointOp(env, func(m *fp.Machine) (contract.AcceptedResult, error) {
			m.NozzleDown()
			return contract.AcceptedResult{Accepted: true}, nil
		})
	case "request.set_price":
		var r contract.PriceData
		if err := decodeData(env.Data, &r); err != nil {
			return s.errorResp(env.ID, contract.CodeBadRequest, "malformed price data"), nil
		}
		if err := s.st.SetPrice(r.ProductID, r.UnitPriceMinor); err != nil {
			return s.wireError(env.ID, err), nil
		}
		events := []contract.Envelope{s.machineEvent("event.price_changed", contract.PriceChangedData{
			ProductID: r.ProductID, UnitPriceMinor: r.UnitPriceMinor,
		})}
		return okResp(env.ID, contract.AcceptedResult{Accepted: true}), events
	case "request.get_totals":
		var r contract.TotalsQuery
		if err := decodeData(env.Data, &r); err != nil || r.Nozzle == "" {
			return s.errorResp(env.ID, contract.CodeBadRequest, "totals need a nozzle"), nil
		}
		tot := s.st.Totals(r.Nozzle)
		return okResp(env.ID, contract.TotalsResult{
			Nozzle: r.Nozzle, VolumeTotalML: tot.VolumeTotalML, AmountTotalMinor: tot.AmountTotalMinor,
		}), nil
	default:
		return s.errorResp(env.ID, contract.CodeUnknownType, "no such request type on the controller"), nil
	}
}

func (s *Service) simplePointOp(env contract.Envelope, op func(*fp.Machine) (contract.AcceptedResult, error)) (*contract.Envelope, []contract.Envelope) {
	var r contract.FpRef
	if err := decodeData(env.Data, &r); err != nil || s.byFP[r.FuellingPoint] == nil {
		return s.errorResp(env.ID, contract.CodeBadRequest, "unknown fuelling point"), nil
	}
	res, err := op(s.byFP[r.FuellingPoint])
	if err != nil {
		return s.wireError(env.ID, err), s.drain(r.FuellingPoint)
	}
	return okResp(env.ID, res), s.drain(r.FuellingPoint)
}

// drain collects a machine's queued events (fp_state, transaction,
// alarm).
func (s *Service) drain(fuellingPoint string) []contract.Envelope {
	m := s.byFP[fuellingPoint]
	if m == nil {
		return nil
	}
	return m.TakeEvents()
}

// machineEvent builds one event envelope (ts from the virtual clock).
func (s *Service) machineEvent(msgType string, data any) contract.Envelope {
	b, _ := json.Marshal(data)
	return contract.Envelope{V: 1, Type: msgType, Ts: s.now(), Data: b}
}

func (s *Service) wireError(id string, err error) *contract.Envelope {
	if ce, ok := err.(*core.Error); ok {
		return s.errorResp(id, ce.Code, ce.Message)
	}
	return s.errorResp(id, contract.CodeInternalError, err.Error())
}

// Process runs one envelope in-process and returns the stamped
// response and its events (the replay engine's entry point).
func (s *Service) Process(mem *server.ConnMemory, env contract.Envelope) (*contract.Envelope, []contract.Envelope) {
	return s.process(mem, env)
}

// Serve opens the controller listener with the service as handler and
// every connection registered as a subscriber.
func (s *Service) Serve(addr string) (net.Listener, error) {
	return server.Serve(addr, s.handler(), s.registerSink, s.dropSink)
}

// ServeObserved is Serve with the connection cap and the connection
// lifecycle observer (server.ServeObserved).
func (s *Service) ServeObserved(addr string, o server.Observer) (net.Listener, error) {
	return server.ServeObserved(addr, s.handler(), s.registerSink, s.dropSink, o)
}

// MuteQueueDepth is the deepest mute queue across the subscriber
// connections: the bound any one connection faces (4096 frames).
func (s *Service) MuteQueueDepth() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	depth := 0
	for _, sink := range s.sinks {
		sink.mu.Lock()
		if len(sink.queue) > depth {
			depth = len(sink.queue)
		}
		sink.mu.Unlock()
	}
	return depth
}

func (s *Service) handler() server.Handler {
	return func(conn server.Conn, env contract.Envelope, mem *server.ConnMemory) (*contract.Envelope, error) {
		return s.Handle(conn, env, mem)
	}
}

func (s *Service) registerSink(conn server.Conn) {
	s.mu.Lock()
	if s.sinksClosed {
		// the shutdown already swept the sinks: this connection
		// arrived in the registration window and must close itself,
		// or it would be served forever with no owner left
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	s.sinks[conn.ID()] = &tcpSink{conn: conn}
	s.mu.Unlock()
}

func (s *Service) dropSink(conn server.Conn) {
	s.mu.Lock()
	delete(s.sinks, conn.ID())
	s.mu.Unlock()
}

// SetCapture collects every event emitted outside the dispatch path
// (control actions, flow ticks); the replay engine captures its
// produced outputs this way.
func (s *Service) SetCapture(fn func(contract.Envelope)) {
	s.mu.Lock()
	s.capture = fn
	s.mu.Unlock()
}

// EmitEvent stamps one machine event with the station wide seq and
// fans it out to the subscriber sinks (control actions and flow ticks
// drive the machines outside the dispatch path).
func (s *Service) EmitEvent(ev contract.Envelope) {
	stamped := ev
	s.stamp(&stamped)
	s.mu.Lock()
	capture := s.capture
	s.mu.Unlock()
	if capture != nil {
		capture(stamped)
	}
	s.emitToSinks(stamped)
}

// SeqSnapshot is the station wide counter value (snapshot support).
func (s *Service) SeqSnapshot() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

// SetSeq seeds the station wide counter (snapshot restore).
func (s *Service) SetSeq(n int64) {
	s.mu.Lock()
	s.seq = n
	s.mu.Unlock()
}
