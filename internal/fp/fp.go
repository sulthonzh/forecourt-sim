// SPDX-License-Identifier: Apache-2.0
package fp

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// Machine is one fuelling point. States are IDLE, NOZZLE, FILLING,
// OFFLINE (PTS-2 R12 page 43). Every transition emits an event.fp_state
// carrying the widget fields; closes emit an event.transaction. Events
// queue in order with seq 0; the service assigns the station wide seq.
//
// The machine is shared by the fcc listener goroutines, the dispenser
// listener goroutines, the control plane and the clock timer
// callbacks, so every exported method takes mu. Lock order: machine,
// then core, then clock; the clock never holds its lock while running
// timer callbacks, so no cycle exists.
type Machine struct {
	mu sync.Mutex

	id                 string
	nozzleID           string
	productID          string
	tankID             string
	station            *core.Station
	clk                *clock.Clock
	rate               int64
	state              string
	authorised         bool
	suspended          bool
	transactionPending bool
	preset             contract.Preset
	price              contract.MinorUnits
	user               string
	tag                string
	delivered          contract.VolumeML
	amount             contract.MinorUnits
	carry              int64
	nozzleUp           bool
	fillMode           string
	tick               int64
	txnStart           string
	txnID              int64
	reported           contract.VolumeML
	authTimer          func()
	authDue            int64
	events             []contract.Envelope
}

// Exported is the serializable machine state for snapshots.
type Exported struct {
	ID                 string          `json:"id"`
	State              string          `json:"state"`
	Authorised         bool            `json:"authorised"`
	Suspended          bool            `json:"suspended"`
	TransactionPending bool            `json:"transaction_pending"`
	Preset             contract.Preset `json:"preset"`
	Price              int64           `json:"price"`
	User               string          `json:"user"`
	Tag                string          `json:"tag"`
	Delivered          int64           `json:"delivered"`
	Amount             int64           `json:"amount"`
	Carry              int64           `json:"carry"`
	NozzleUp           bool            `json:"nozzle_up"`
	FillMode           string          `json:"fill_mode"`
	Tick               int64           `json:"tick"`
	TxnStart           string          `json:"txn_start"`
	TxnID              int64           `json:"txn_id"`
	Reported           int64           `json:"reported"`
	AuthDue            int64           `json:"auth_due"`
}

// Export captures the machine state (snapshot support).
func (m *Machine) Export() Exported {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.exported()
}

// exported is Export without the lock (caller holds mu).
func (m *Machine) exported() Exported {
	return Exported{
		ID: m.id, State: m.state,
		Authorised: m.authorised, Suspended: m.suspended, TransactionPending: m.transactionPending,
		Preset: m.preset, Price: int64(m.price), User: m.user, Tag: m.tag,
		Delivered: int64(m.delivered), Amount: int64(m.amount), Carry: m.carry,
		NozzleUp: m.nozzleUp, FillMode: m.fillMode, Tick: m.tick,
		TxnStart: m.txnStart, TxnID: m.txnID, Reported: int64(m.reported),
		AuthDue: m.authDue,
	}
}

// Import restores the machine state and re-arms the authorisation
// timer if it was armed and still due in the future.
func (m *Machine) Import(e Exported) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state = e.State
	m.authorised = e.Authorised
	m.suspended = e.Suspended
	m.transactionPending = e.TransactionPending
	m.preset = e.Preset
	m.price = contract.MinorUnits(e.Price)
	m.user = e.User
	m.tag = e.Tag
	m.delivered = contract.VolumeML(e.Delivered)
	m.amount = contract.MinorUnits(e.Amount)
	m.carry = e.Carry
	m.nozzleUp = e.NozzleUp
	m.setFillMode(e.FillMode)
	m.tick = e.Tick
	m.txnStart = e.TxnStart
	m.txnID = e.TxnID
	m.reported = contract.VolumeML(e.Reported)
	m.disarmAuth()
	m.authDue = e.AuthDue
	if m.authDue > m.clk.Nanos() {
		due := m.authDue
		m.authTimer = m.clk.After(time.Duration(due-m.clk.Nanos()), func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.state == "IDLE" && m.authorised {
				m.authorised = false
				m.preset = contract.Preset{Kind: "none"}
				m.emitState()
			}
		})
	}
}

// New builds one machine; rate is its flow in mL per second (the app
// draws it from the seeded jitter so replays match).
func New(id, nozzleID string, station *core.Station, clk *clock.Clock, rateMLs int64) *Machine {
	return &Machine{
		id:        id,
		nozzleID:  nozzleID,
		productID: station.ProductOf(nozzleID),
		tankID:    station.TankOf(nozzleID),
		station:   station,
		clk:       clk,
		rate:      rateMLs,
		state:     "IDLE",
		preset:    contract.Preset{Kind: "none"},
		fillMode:  "realtime",
	}
}

// Jitter is the plan's flow-rate formula: 666 + Intn(41) - 20 mL/s,
// range 646 to 686, drawn once per fuelling point from the seeded rng.
func Jitter(r *clock.Rng) int64 { return 666 + int64(r.Intn(41)) - 20 }

// NozzleID is the machine's nozzle id.
func (m *Machine) NozzleID() string { return m.nozzleID }

// State is the current machine state.
func (m *Machine) State() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

// ID is the fuelling point id.
func (m *Machine) ID() string { return m.id }

// TakeEvents drains queued envelopes.
func (m *Machine) TakeEvents() []contract.Envelope {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.events
	m.events = nil
	return out
}

func (m *Machine) now() string { return m.clk.Now().UTC().Format(contract.TsLayout) }

func (m *Machine) emit(msgType string, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	m.events = append(m.events, contract.Envelope{V: 1, Type: msgType, Ts: m.now(), Data: b})
}

func (m *Machine) emitState() { m.emit("event.fp_state", m.status()) }

// status is Status without the lock (caller holds mu).
func (m *Machine) status() contract.FpStatus {
	return contract.FpStatus{
		FuellingPoint:      m.id,
		State:              m.state,
		Authorised:         m.authorised,
		Suspended:          m.suspended,
		TransactionPending: m.transactionPending,
		Nozzle:             m.nozzleID,
		ProductID:          m.productID,
		DeliveredML:        m.delivered,
		AmountMinor:        m.amount,
		UnitPriceMinor:     m.price,
		UserID:             m.user,
		TransactionID:      m.txnID,
	}
}

// Status is the widget: state, flags, live volume, amount, price,
// grade, nozzle and last user.
func (m *Machine) Status() contract.FpStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status()
}

// SetFillMode switches realtime / instant (control action).
func (m *Machine) SetFillMode(mode string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setFillMode(mode)
}

func (m *Machine) setFillMode(mode string) {
	if mode == "realtime" || mode == "instant" {
		m.fillMode = mode
	}
}

func (m *Machine) armAuth() {
	m.disarmAuth()
	m.authDue = m.clk.Nanos() + 120000000000
	m.authTimer = m.clk.After(120000000000, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		// the authorisation expiry is a simulator policy: it only
		// touches an idle authorised point
		if m.state == "IDLE" && m.authorised {
			m.authorised = false
			m.preset = contract.Preset{Kind: "none"}
			m.emitState()
		}
	})
}

func (m *Machine) disarmAuth() {
	if m.authTimer != nil {
		m.authTimer()
		m.authTimer = nil
	}
	m.authDue = -1
}

// Authorise applies the request.authorise transitions of the
// controller message table (docs/contract/controller.md): a fresh
// authorise, an authorise with the nozzle already up, and the resume
// of a suspended fill; request.preset's authorised-point update also
// lands here. An amount preset on a product priced zero is refused
// (the clamp would divide by zero).
func (m *Machine) Authorise(nozzleID string, preset contract.Preset, userID string) (contract.AcceptedResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "OFFLINE" {
		return contract.AcceptedResult{}, &core.Error{Code: contract.CodeBadRequest, Message: "point is locked"}
	}
	if nozzleID != "" && nozzleID != m.nozzleID {
		return contract.AcceptedResult{}, &core.Error{Code: contract.CodeNotFound, Message: "unknown nozzle " + nozzleID}
	}
	price := m.price
	if m.state != "FILLING" {
		// a fresh capture; a running transaction keeps the price
		// captured at its first authorise (the semantics note in
		// docs/contract/controller.md)
		captured, err := m.station.Authorise(m.id, m.nozzleID, preset)
		if err != nil {
			return contract.AcceptedResult{}, err
		}
		if preset.Kind == "amount" && preset.AmountMinor != nil && captured == 0 {
			return contract.AcceptedResult{}, &core.Error{Code: contract.CodeBadRequest, Message: "amount preset needs a price above zero"}
		}
		price = captured
	}
	// mid fill the preset and stock were validated at the first
	// authorise; the re-authorise only updates preset and user
	if !m.authorised {
		if m.state == "NOZZLE" {
			// request.authorise with the nozzle up starts the flow
			// (the controller message table)
			m.authorised = true
			m.startFill()
		} else {
			// request.authorise at IDLE keeps the point idle (the
			// controller message table)
			m.authorised = true
		}
	} else if m.suspended && m.state == "FILLING" {
		// request.authorise resumes a suspended fill (the controller
		// message table)
		m.suspended = false
	}
	m.preset = preset
	m.price = price
	m.user = userID
	m.armAuth()
	m.emitState()
	return contract.AcceptedResult{Accepted: true, UnitPriceMinor: price}, nil
}

// startFill enters FILLING and opens the flow window.
func (m *Machine) startFill() {
	m.state = "FILLING"
	m.txnStart = m.now()
}

// UpdatePreset is request.preset: change the preset of an authorised
// point (the controller message table).
func (m *Machine) UpdatePreset(preset contract.Preset) (contract.AcceptedResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.authorised {
		return contract.AcceptedResult{}, &core.Error{Code: contract.CodeBadRequest, Message: "point is not authorised"}
	}
	if preset.Kind == "amount" && preset.AmountMinor != nil && m.price == 0 {
		return contract.AcceptedResult{}, &core.Error{Code: contract.CodeBadRequest, Message: "amount preset needs a price above zero"}
	}
	m.preset = preset
	m.emitState()
	return contract.AcceptedResult{Accepted: true, UnitPriceMinor: m.price}, nil
}

// KeypadPreset sets the volume on a full-tank authorisation (the
// full tank preset kind of request.authorise in the controller
// message table).
func (m *Machine) KeypadPreset(volumeML contract.VolumeML) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.authorised && m.preset.Kind == "full_tank" {
		m.preset = contract.Preset{Kind: "volume", VolumeML: &volumeML}
		m.emitState()
	}
}

// Stop suspends a running fill (request.stop in the controller
// message table).
func (m *Machine) Stop() (contract.AcceptedResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "FILLING" {
		m.suspended = true
		m.emitState()
	}
	return contract.AcceptedResult{Accepted: true}, nil
}

// Lock goes OFFLINE (request.lock / unlock in the controller message
// table); a running fill closes its transaction.
func (m *Machine) Lock() (contract.AcceptedResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "OFFLINE" {
		return contract.AcceptedResult{Accepted: true}, nil
	}
	if m.state == "FILLING" {
		m.closeTxn("OFFLINE")
	} else {
		m.state = "OFFLINE"
		m.emitState()
	}
	return contract.AcceptedResult{Accepted: true}, nil
}

// Unlock returns an OFFLINE point to IDLE (request.lock / unlock in
// the controller message table).
func (m *Machine) Unlock() (contract.AcceptedResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "OFFLINE" {
		m.state = "IDLE"
		m.emitState()
	}
	return contract.AcceptedResult{Accepted: true}, nil
}

// Clear acknowledges a delivered transaction (request.clear in the
// controller message table): the point lands on IDLE with the
// pending flag cleared and the widget reset.
func (m *Machine) Clear() (contract.AcceptedResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.transactionPending && (m.state == "IDLE" || m.state == "NOZZLE") {
		m.transactionPending = false
		m.delivered = 0
		m.amount = 0
		m.carry = 0
		m.tick = 0
		m.nozzleUp = false
		m.state = "IDLE"
		m.emitState()
	}
	return contract.AcceptedResult{Accepted: true}, nil
}

// NozzleUp applies the nozzle-up transitions: an authorised point
// starts its fill, an unauthorised point sits at NOZZLE
// (request.nozzle_up / nozzle_down in the controller message table).
func (m *Machine) NozzleUp() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "OFFLINE" {
		return
	}
	if m.state == "IDLE" {
		m.nozzleUp = true
		if m.authorised {
			m.startFill()
		} else {
			m.state = "NOZZLE"
		}
		m.emitState()
	}
}

// NozzleDown applies the nozzle-down transitions (request.nozzle_up
// / nozzle_down in the controller message table): a running fill
// closes its transaction, the other states clear the pending
// acknowledgment.
func (m *Machine) NozzleDown() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "FILLING" {
		m.nozzleUp = false
		m.closeTxn("IDLE")
		return
	}
	if m.state == "NOZZLE" {
		m.nozzleUp = false
		m.state = "IDLE"
		if m.transactionPending {
			m.transactionPending = false
			m.delivered = 0
			m.amount = 0
		}
		m.emitState()
		return
	}
	if m.state == "IDLE" && m.transactionPending {
		m.transactionPending = false
		m.delivered = 0
		m.amount = 0
		m.emitState()
	}
}

// TagRead stores a tag; the next transaction carries it in its
// transactionData tag columns (event.transaction in the controller
// message table).
func (m *Machine) TagRead(tag string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tag = tag
}

// FillZero closes a running fill with volume 0; the operation is
// repo-owned (the PTS-2 page 64 row it paraphrases was never
// committed to this repository).
func (m *Machine) FillZero() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "FILLING" {
		return
	}
	m.delivered = 0
	m.amount = 0
	m.closeTxn("")
}

// FlowTick is one 100 ms flow step (the cadence is the simulator's
// flow policy, not a contract row); the station drives all
// machines in fuelling-point order from a single ticker.
func (m *Machine) FlowTick() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "FILLING" || m.suspended {
		return
	}
	m.tick++
	limitVolume := contract.VolumeML(-1)
	limitAmount := contract.MinorUnits(-1)
	switch m.preset.Kind {
	case "volume":
		if m.preset.VolumeML != nil {
			limitVolume = *m.preset.VolumeML
		}
	case "amount":
		if m.preset.AmountMinor != nil && m.price > 0 {
			limitAmount = *m.preset.AmountMinor
			limitVolume = core.ImpliedVolume(limitAmount, m.price)
		}
	}
	// instant mode: the whole preset lands on the first tick
	if m.fillMode == "instant" && m.tick == 1 && limitVolume >= 0 {
		m.delivered = limitVolume
		if limitAmount >= 0 {
			m.amount = limitAmount
		} else {
			m.amount = core.Amount(m.price, m.delivered)
		}
		m.closeTxn("")
		return
	}
	carry := m.carry + m.rate*100
	delta := contract.VolumeML(carry / 1000)
	m.carry = carry % 1000
	exhausted := false
	room := m.station.Available(m.tankID)
	if delta >= room {
		delta = room
		exhausted = true
	}
	if limitVolume >= 0 && m.delivered+delta >= limitVolume {
		delta = limitVolume - m.delivered
		exhausted = false
	}
	if delta < 0 {
		delta = 0
	}
	m.delivered += delta
	m.amount = core.Amount(m.price, m.delivered)
	m.station.AddOpenDelivered(m.tankID, m.delivered-m.reported)
	m.reported = m.delivered
	if exhausted {
		m.closeTxn("")
		m.emit("event.alarm", contract.AlarmData{Code: "tank_empty", Device: m.tankID, Severity: "critical", Detail: "tank exhausted mid fill"})
		return
	}
	if limitVolume >= 0 && m.delivered >= limitVolume {
		// an amount preset closes exactly on its amount; the implied
		// volume is the volume that lands there
		if limitAmount >= 0 {
			m.amount = limitAmount
		}
		m.closeTxn("")
		return
	}
	// event.fp_state goes out every 1000 ms (the controller message
	// table)
	if m.tick%10 == 0 {
		m.emitState()
	}
}

// closeTxn ends a fill: transaction, ledger sale, close state and the
// pending flag. finalState overrides the close state (the lock path).
func (m *Machine) closeTxn(finalState string) {
	txn := contract.Transaction{
		FuellingPoint:  m.id,
		Nozzle:         m.nozzleID,
		UserID:         m.user,
		VolumeML:       m.delivered,
		AmountMinor:    m.amount,
		UnitPriceMinor: m.price,
		Ts:             m.now(),
		TsStart:        m.txnStart,
		TCVolumeML:     m.delivered,
		TagLength:      len(m.tag),
		Tag:            m.tag,
	}
	txn.TransactionID = m.station.NextTransactionID()
	m.station.AddOpenDelivered(m.tankID, -m.reported)
	m.reported = 0
	m.station.RecordSale(&txn)
	tot := m.station.Totals(m.nozzleID)
	txn.VolumeTotalML = tot.VolumeTotalML
	txn.AmountTotalMinor = tot.AmountTotalMinor
	m.tag = ""
	m.preset = contract.Preset{Kind: "none"}
	m.transactionPending = true
	m.txnID = txn.TransactionID
	m.emit("event.transaction", txn)
	if finalState == "" {
		if m.nozzleUp {
			finalState = "NOZZLE"
		} else {
			finalState = "IDLE"
		}
	}
	m.state = finalState
	m.emitState()
}
