package dispenser

import (
	"encoding/json"
	"sync"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
	"github.com/sulthonzh/forecourt-sim/internal/fp"
)

func jsonUnmarshal(raw json.RawMessage, into any) error { return json.Unmarshal(raw, into) }

// Dispenser is one dispenser device: a fuelling-point machine plus the
// device level event surface (dispenser_state, device_status) of the
// dispenser contract. The fcc drives the same machines in process;
// the standalone dispenser subcommand exposes this type over TCP.
// Device goroutines, control actions and flow ticks share it, so the
// mutable surface fields (lastState, events) take mu. Lock order:
// dispenser, then machine, then core, then clock.
type Dispenser struct {
	mu sync.Mutex

	id        string
	nozzleID  string
	station   *core.Station
	clk       *clock.Clock
	fp        *fp.Machine
	lastState string
	events    []contract.Envelope
}

// New builds one dispenser around a fuelling point. rateMLs is the
// seeded flow rate (fp.Jitter).
func New(id, nozzleID string, station *core.Station, clk *clock.Clock, rateMLs int64) *Dispenser {
	return Wrap(id, fp.New(id, nozzleID, station, clk, rateMLs), station, clk)
}

// Wrap builds a dispenser surface over an existing fuelling-point
// machine (the station drives one machine set from the fcc and the
// dispenser listener).
func Wrap(id string, machine *fp.Machine, station *core.Station, clk *clock.Clock) *Dispenser {
	d := &Dispenser{
		id:       id,
		nozzleID: machine.NozzleID(),
		station:  station,
		clk:      clk,
		fp:       machine,
	}
	d.lastState = d.fp.State()
	return d
}

// ID is the dispenser id.
func (d *Dispenser) ID() string { return d.id }

// NozzleID is the nozzle the dispenser serves.
func (d *Dispenser) NozzleID() string { return d.nozzleID }

// State is the device level state (same four states as the point).
func (d *Dispenser) State() string { return d.fp.State() }

// Machine exposes the wrapped fuelling-point machine (the fcc uses it
// to drive flow ticks and the widget directly).
func (d *Dispenser) Machine() *fp.Machine { return d.fp }

func (d *Dispenser) now() string { return d.clk.Now().UTC().Format(contract.TsLayout) }

// emit queues an envelope; the caller holds d.mu.
func (d *Dispenser) emit(msgType string, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	d.events = append(d.events, contract.Envelope{V: 1, Type: msgType, Ts: d.now(), Data: b})
}

// sync emits event.dispenser_state when the underlying state changed;
// the caller holds d.mu.
func (d *Dispenser) sync() {
	if st := d.fp.State(); st != d.lastState {
		d.lastState = st
		d.emit("event.dispenser_state", d.Status())
	}
}

// Status is the device level status with per-nozzle widget fields.
func (d *Dispenser) Status() contract.DispenserStatus {
	return contract.DispenserStatus{
		Dispenser: d.id,
		State:     d.fp.State(),
		Nozzles:   []contract.FpStatus{d.fp.Status()},
	}
}

// GetStatus answers request.get_status.
func (d *Dispenser) GetStatus() contract.DispenserStatus { return d.Status() }

// TakeEvents drains the dispenser queue plus the machine's transaction
// and alarm events (the fp_state events ride inside dispenser_state
// here, so they are not forwarded).
func (d *Dispenser) TakeEvents() []contract.Envelope {
	d.mu.Lock()
	out := d.events
	d.events = nil
	d.mu.Unlock()
	for _, ev := range d.fp.TakeEvents() {
		switch ev.Type {
		case "event.transaction", "event.alarm":
			out = append(out, ev)
		}
	}
	return out
}

// Authorise applies the fuelling-point rows (3, 5, 7, 12).
func (d *Dispenser) Authorise(data contract.AuthoriseData) (contract.AcceptedResult, error) {
	preset := contract.Preset{Kind: "none"}
	if data.Preset != nil {
		preset = *data.Preset
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.fp.Authorise(data.Nozzle, preset, data.UserID)
	d.sync()
	return res, err
}

// UpdatePreset is request.preset.
func (d *Dispenser) UpdatePreset(preset contract.Preset) (contract.AcceptedResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.fp.UpdatePreset(preset)
	d.sync()
	return res, err
}

// Stop suspends a running fill (row 6).
func (d *Dispenser) Stop() (contract.AcceptedResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.fp.Stop()
	d.sync()
	return res, err
}

// Lock goes OFFLINE (row 1) with a device_status event.
func (d *Dispenser) Lock() (contract.AcceptedResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.fp.Lock()
	d.emit("event.device_status", contract.DeviceStatusData{Device: d.id, State: d.fp.State()})
	d.sync()
	return res, err
}

// Unlock returns to IDLE (row 2) with a device_status event.
func (d *Dispenser) Unlock() (contract.AcceptedResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.fp.Unlock()
	d.emit("event.device_status", contract.DeviceStatusData{Device: d.id, State: d.fp.State()})
	d.sync()
	return res, err
}

// Clear acknowledges a delivered transaction (row 7 close handling).
func (d *Dispenser) Clear() (contract.AcceptedResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	res, err := d.fp.Clear()
	d.sync()
	return res, err
}

// NozzleUp applies rows 3 and 4a.
func (d *Dispenser) NozzleUp() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fp.NozzleUp()
	d.sync()
}

// NozzleDown applies rows 4, 7 close and row 17.
func (d *Dispenser) NozzleDown() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fp.NozzleDown()
	d.sync()
}

// SetPrice is request.set_price (row 8).
func (d *Dispenser) SetPrice(price contract.PriceData) error {
	return d.station.SetPrice(price.ProductID, price.UnitPriceMinor)
}

// GetPrice is request.get_price: prices readable back (page 63).
func (d *Dispenser) GetPrice(nozzle string) (contract.PriceResult, error) {
	if nozzle != d.nozzleID {
		return contract.PriceResult{}, &core.Error{Code: "not_found", Message: "unknown nozzle " + nozzle}
	}
	productID := d.station.ProductOf(d.nozzleID)
	return contract.PriceResult{ProductID: productID, UnitPriceMinor: d.station.Price(productID)}, nil
}

// GetTotals is request.get_totals: per-nozzle totalisers (row 8).
func (d *Dispenser) GetTotals(nozzle string) (contract.TotalsResult, error) {
	if nozzle != d.nozzleID {
		return contract.TotalsResult{}, &core.Error{Code: "not_found", Message: "unknown nozzle " + nozzle}
	}
	return d.station.Totals(nozzle), nil
}

// SetFillMode switches the flow mode of the machine.
func (d *Dispenser) SetFillMode(mode string) { d.fp.SetFillMode(mode) }

// FlowTick drives the wrapped machine and syncs the device state.
func (d *Dispenser) FlowTick() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fp.FlowTick()
	d.sync()
}

// KeypadPreset forwards the customer keypad preset (fp row 8).
func (d *Dispenser) KeypadPreset(volumeML contract.VolumeML) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fp.KeypadPreset(volumeML)
	d.sync()
}

// TagRead forwards a tag read at the pump reader (fp row 19).
func (d *Dispenser) TagRead(tag string) { d.fp.TagRead(tag) }

// FillZero forwards the zero-volume fill (fp row 15, page 64).
func (d *Dispenser) FillZero() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fp.FillZero()
	d.sync()
}
