// SPDX-License-Identifier: Apache-2.0
// Package fp holds the fuelling-point state machine (PTS-2 R12 page 43
// states) with flow accumulation, preset cut-offs and alarms.
package fp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

func doc() contract.StationDocument {
	return contract.StationDocument{
		StationID: "stn-01",
		Name:      "Forecourt Sim Station One",
		Currency:  "IDR",
		Products: []contract.Product{
			{ID: "GAS95", Name: "Gasoline 95", UnitPriceMinor: 10000},
			{ID: "DSL", Name: "Diesel", UnitPriceMinor: 6800},
		},
		Tanks: []contract.Tank{
			{ID: "T1", ProductID: "GAS95", CapacityML: 30000000, OpeningStockML: 20000000},
			{ID: "T3", ProductID: "DSL", CapacityML: 20000000, OpeningStockML: 10000000},
		},
		FuellingPoints: []contract.FuellingPoint{
			{ID: "FP1", Label: "1", Nozzles: []contract.Nozzle{{ID: "FP1.1", ProductID: "GAS95"}}},
			{ID: "FP2", Label: "2", Nozzles: []contract.Nozzle{{ID: "FP2.1", ProductID: "GAS95"}}},
			{ID: "FP4", Label: "4", Nozzles: []contract.Nozzle{{ID: "FP4.1", ProductID: "DSL"}}},
		},
	}
}

func epoch() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func setup(t *testing.T, rate int64) (*Machine, *core.Station, *clock.Clock) {
	t.Helper()
	st, err := core.Load(doc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(epoch(), 2027)
	return New("FP1", "FP1.1", st, clk, rate), st, clk
}

func tickN(m *Machine, n int) {
	for i := 0; i < n; i++ {
		m.FlowTick()
	}
}

func lastTxn(t *testing.T, m *Machine) contract.Transaction {
	t.Helper()
	var txn contract.Transaction
	found := false
	for _, ev := range m.TakeEvents() {
		if ev.Type == "event.transaction" {
			if err := unmarshalData(ev.Data, &txn); err != nil {
				t.Fatal(err)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("no event.transaction was emitted")
	}
	return txn
}

func authFP1(t *testing.T, m *Machine, preset contract.Preset) {
	t.Helper()
	if _, err := m.Authorise("FP1.1", preset, "cashier-1"); err != nil {
		t.Fatal(err)
	}
}

func volume(v contract.VolumeML) *contract.VolumeML { return &v }

func amountPtr(a contract.MinorUnits) *contract.MinorUnits { return &a }

func unmarshalData(raw json.RawMessage, into any) error {
	return json.Unmarshal(raw, into)
}

func TestRow3AuthoriseInIdle(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	if m.State() != "IDLE" || !m.Status().Authorised {
		t.Fatalf("want IDLE authorised, got %s %+v", m.State(), m.Status())
	}
	if m.price != 10000 || m.user != "cashier-1" {
		t.Fatalf("price snapshot and user not stored: %d %q", m.price, m.user)
	}
}

func TestRow4NozzleUpUnauthorised(t *testing.T) {
	m, _, _ := setup(t, 666)
	m.NozzleUp()
	if m.State() != "NOZZLE" {
		t.Fatalf("want NOZZLE, got %s", m.State())
	}
	m.NozzleDown()
	if m.State() != "IDLE" {
		t.Fatalf("want IDLE after nozzle down, got %s", m.State())
	}
}

func TestRow4aNozzleUpAuthorisedStartsFilling(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	m.NozzleUp()
	if m.State() != "FILLING" {
		t.Fatalf("want FILLING at once, got %s", m.State())
	}
}

func TestRow5AuthoriseWithNozzleUp(t *testing.T) {
	m, _, _ := setup(t, 666)
	m.NozzleUp()
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	if m.State() != "FILLING" {
		t.Fatalf("want FILLING, got %s", m.State())
	}
	tickN(m, 1)
	if m.delivered <= 0 {
		t.Fatalf("flow must grow after the first tick: %d", m.delivered)
	}
}

func TestRow13VolumePresetClosesExactly(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	m.NozzleUp()
	tickN(m, 200)
	txn := lastTxn(t, m)
	if txn.VolumeML != 10000 || txn.AmountMinor != 100000 {
		t.Fatalf("want 10000 mL and 100000, got %d and %d", txn.VolumeML, txn.AmountMinor)
	}
	if txn.UnitPriceMinor != 10000 || txn.TransactionID != 1 {
		t.Fatalf("price snapshot and id: %+v", txn)
	}
	if m.State() != "NOZZLE" || !m.Status().TransactionPending {
		t.Fatalf("want NOZZLE with pending, got %s pending %t", m.State(), m.Status().TransactionPending)
	}
	tot := m.station.Totals("FP1.1")
	if tot.VolumeTotalML != 10000 || tot.AmountTotalMinor != 100000 {
		t.Fatalf("totals: %+v", tot)
	}
}

func TestRow14NozzleDownMidFlow(t *testing.T) {
	m, _, _ := setup(t, 500)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	m.NozzleUp()
	tickN(m, 100) // 500 mL/s, 100 ms ticks: exactly 5000 mL
	m.NozzleDown()
	txn := lastTxn(t, m)
	if txn.VolumeML != 5000 || txn.AmountMinor != 50000 {
		t.Fatalf("want 5000 mL and 50000, got %d and %d", txn.VolumeML, txn.AmountMinor)
	}
	if m.State() != "IDLE" || !m.Status().TransactionPending {
		t.Fatalf("want IDLE pending, got %s", m.State())
	}
}

func TestRow15FillZero(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "none"})
	m.NozzleUp()
	tickN(m, 5)
	m.FillZero()
	txn := lastTxn(t, m)
	if txn.VolumeML != 0 || txn.AmountMinor != 0 {
		t.Fatalf("fill_zero must close with volume 0 amount 0, got %d/%d", txn.VolumeML, txn.AmountMinor)
	}
}

func TestRow16TankExhaustedClampsAndAlarms(t *testing.T) {
	d := doc()
	d.Tanks[0].OpeningStockML = 11000
	st, err := core.Load(d, "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(epoch(), 2027)
	m := New("FP1", "FP1.1", st, clk, 666)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	// another dispenser's sale drains T1 to 1000 mL while FP1 fills
	if err := st.RecordSale(&contract.Transaction{FuellingPoint: "FP2", Nozzle: "FP2.1", VolumeML: 10000, AmountMinor: 100000}); err != nil {
		t.Fatal(err)
	}
	m.NozzleUp()
	tickN(m, 20)
	var txn contract.Transaction
	alarmSeen := false
	for _, ev := range m.TakeEvents() {
		switch ev.Type {
		case "event.transaction":
			if err := unmarshalData(ev.Data, &txn); err != nil {
				t.Fatal(err)
			}
		case "event.alarm":
			var al contract.AlarmData
			if err := unmarshalData(ev.Data, &al); err != nil {
				t.Fatal(err)
			}
			if al.Code == "tank_empty" && al.Device == "T1" {
				alarmSeen = true
			}
		}
	}
	if txn.VolumeML != 1000 || txn.AmountMinor != 10000 {
		t.Fatalf("want clamped 1000 mL and 10000, got %d/%d", txn.VolumeML, txn.AmountMinor)
	}
	if !alarmSeen {
		t.Fatal("want a tank_empty alarm for T1")
	}
}

func TestRow18PriceChangeKeepsSnapshot(t *testing.T) {
	m, st, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "none"})
	m.NozzleUp()
	tickN(m, 30)
	if err := st.SetPrice("GAS95", 12000); err != nil {
		t.Fatal(err)
	}
	tickN(m, 200)
	m.NozzleDown()
	txn := lastTxn(t, m)
	if txn.UnitPriceMinor != 10000 {
		t.Fatalf("running transaction must keep the authorise-time price, got %d", txn.UnitPriceMinor)
	}
	if txn.AmountMinor != core.Amount(10000, txn.VolumeML) {
		t.Fatalf("amount must use the snapshot price: %d vs %d", txn.AmountMinor, core.Amount(10000, txn.VolumeML))
	}
}

// TestRow18bReAuthoriseMidFillKeepsThePrice: a second authorise on a
// running transaction must not re-capture the live price; the running
// transaction keeps the price captured at its first authorise.
func TestRow18bReAuthoriseMidFillKeepsThePrice(t *testing.T) {
	m, st, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "none"})
	m.NozzleUp()
	tickN(m, 10)
	if err := st.SetPrice("GAS95", 20000); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Authorise("FP1.1", contract.Preset{Kind: "none"}, "cashier-1"); err != nil {
		t.Fatal(err)
	}
	tickN(m, 220)
	m.NozzleDown()
	txn := lastTxn(t, m)
	if txn.UnitPriceMinor != 10000 {
		t.Fatalf("re-authorise mid fill must keep the captured price, got %d", txn.UnitPriceMinor)
	}
	if txn.AmountMinor != core.Amount(10000, txn.VolumeML) {
		t.Fatalf("amount must use the captured price: %d vs %d", txn.AmountMinor, core.Amount(10000, txn.VolumeML))
	}
}

func TestRow19TagRidesTheNextTransaction(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(1000)})
	m.TagRead("TAG-1234")
	m.NozzleUp()
	tickN(m, 30)
	txn := lastTxn(t, m)
	if txn.Tag != "TAG-1234" || txn.TagLength != 8 {
		t.Fatalf("want tag TAG-1234 length 8, got %q/%d", txn.Tag, txn.TagLength)
	}
}

func TestRow9AuthoriseExpiry(t *testing.T) {
	m, _, clk := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	if err := clk.Advance(120 * time.Second); err != nil {
		t.Fatal(err)
	}
	if m.Status().Authorised {
		t.Fatal("authorisation must expire after 120 s virtual")
	}
}

func TestRow17ClearResetsPendingAndDelivered(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	m.NozzleUp()
	tickN(m, 200) // close with nozzle up
	if _, err := m.Clear(); err != nil {
		t.Fatal(err)
	}
	// row 17: clear lands on IDLE with pending cleared
	if m.State() != "IDLE" || m.Status().TransactionPending {
		t.Fatalf("after clear: state %s pending %t", m.State(), m.Status().TransactionPending)
	}
	if m.delivered != 0 || m.amount != 0 {
		t.Fatalf("clear must reset the widget: %d/%d", m.delivered, m.amount)
	}
}

func TestRow11and12StopAndResume(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "none"})
	m.NozzleUp()
	if _, err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	if !m.Status().Suspended {
		t.Fatal("want suspended")
	}
	tickN(m, 10)
	if m.delivered != 0 {
		t.Fatalf("suspended flow must halt: %d", m.delivered)
	}
	if _, err := m.Authorise("FP1.1", contract.Preset{Kind: "none"}, "cashier-2"); err != nil {
		t.Fatal(err)
	}
	if m.Status().Suspended {
		t.Fatal("authorise must resume a suspended fill")
	}
	tickN(m, 1)
	if m.delivered <= 0 {
		t.Fatal("flow must resume")
	}
}

func TestRow2LockMidFillClosesTheSale(t *testing.T) {
	m, _, _ := setup(t, 500)
	authFP1(t, m, contract.Preset{Kind: "none"})
	m.NozzleUp()
	tickN(m, 40)
	if _, err := m.Lock(); err != nil {
		t.Fatal(err)
	}
	if m.State() != "OFFLINE" {
		t.Fatalf("want OFFLINE, got %s", m.State())
	}
	txn := lastTxn(t, m)
	if txn.VolumeML != 2000 {
		t.Fatalf("lock mid-fill must close the transaction: %d", txn.VolumeML)
	}
	if _, err := m.Unlock(); err != nil {
		t.Fatal(err)
	}
	if m.State() != "IDLE" {
		t.Fatalf("want IDLE after unlock, got %s", m.State())
	}
}

func TestRow8KeypadPresetOnFullTank(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "full_tank"})
	m.KeypadPreset(5000)
	if m.preset.Kind != "volume" || m.preset.VolumeML == nil || *m.preset.VolumeML != 5000 {
		t.Fatalf("keypad preset must set the volume: %+v", m.preset)
	}
}

func TestAuthoriseAmountPresetZeroPrice(t *testing.T) {
	d := doc()
	d.Products[0].UnitPriceMinor = 0
	st, err := core.Load(d, "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(epoch(), 2027)
	m := New("FP1", "FP1.1", st, clk, 666)
	_, err = m.Authorise("FP1.1", contract.Preset{Kind: "amount", AmountMinor: amountPtr(100000)}, "cashier-1")
	if err == nil || !strings.Contains(err.Error(), "bad_request") {
		t.Fatalf("amount preset with price 0 must answer bad_request, got %v", err)
	}
}

func TestInstantModeFillsAtTheFirstTick(t *testing.T) {
	m, _, _ := setup(t, 666)
	m.SetFillMode("instant")
	authFP1(t, m, contract.Preset{Kind: "volume", VolumeML: volume(10000)})
	m.NozzleUp()
	tickN(m, 1)
	txn := lastTxn(t, m)
	if txn.VolumeML != 10000 || txn.AmountMinor != 100000 {
		t.Fatalf("instant must deliver the whole preset on the first tick: %d/%d", txn.VolumeML, txn.AmountMinor)
	}
}

func TestAmountPresetClampExact(t *testing.T) {
	m, _, _ := setup(t, 666)
	authFP1(t, m, contract.Preset{Kind: "amount", AmountMinor: amountPtr(82094)})
	m.NozzleUp()
	tickN(m, 300)
	txn := lastTxn(t, m)
	// price 6650? No: GAS95 is 10000 here, so 82094 lands on 8209 mL (integer)
	if txn.AmountMinor != 82094 {
		t.Fatalf("amount preset must close exactly on the amount, got %d", txn.AmountMinor)
	}
	if txn.VolumeML != 8209 {
		t.Fatalf("implied volume for price 10000 amount 82094 is 8209, got %d", txn.VolumeML)
	}
}

func TestFlowJitterRange(t *testing.T) {
	// the per-point rate lives in [646, 686] for seed 2027 and point FP1
	clk := clock.New(epoch(), 2027)
	for i := 0; i < 50; i++ {
		r := Jitter(clk.Rng())
		if r < 646 || r > 686 {
			t.Fatalf("jitter out of range: %d", r)
		}
	}
}

// TestAmountPresetDeliversTheRoundedBoundaryVolume: the amount
// preset's delivered volume rides core.ImpliedVolume through
// FlowTick's clamp (the same path the wire transaction sees). At the
// exact half-remainder boundary (10005*1000 = 1000*10000 + 5000 at
// price 10000) the rounding term decides: 1001 mL, not 1000.
func TestAmountPresetDeliversTheRoundedBoundaryVolume(t *testing.T) {
	m, _, _ := setup(t, 666)
	m.SetFillMode("instant")
	authFP1(t, m, contract.Preset{Kind: "amount", AmountMinor: amountPtr(10005)})
	m.NozzleUp()
	tickN(m, 1)
	txn := lastTxn(t, m)
	if txn.VolumeML != 1001 {
		t.Fatalf("amount 10005 at price 10000 must deliver the rounded 1001 mL, got %d", txn.VolumeML)
	}
	if txn.AmountMinor != 10005 {
		t.Fatalf("the instant fill closes exactly on the amount, got %d", txn.AmountMinor)
	}
}

// TestKeypadPresetUnauthorisedIsANoOp: the authorised precondition
// guards KeypadPreset. An unauthorised point ignores the keypad
// volume - the preset does not arm and the state does not change. The
// mutated direction is reachable through Import, which carries Preset
// without the authorised flag (a restored snapshot).
func TestKeypadPresetUnauthorisedIsANoOp(t *testing.T) {
	m, _, _ := setup(t, 666)
	m.KeypadPreset(5000)
	if m.authorised || m.preset.VolumeML != nil {
		t.Fatalf("a keypad preset on an unauthorised point must be a no-op: authorised=%t preset=%+v", m.authorised, m.preset)
	}
	// the snapshot-restored shape: authorised false with a
	// full_tank preset carried by Export/Import
	e := m.Export()
	e.Authorised = false
	e.Preset = contract.Preset{Kind: "full_tank"}
	m.Import(e)
	m.KeypadPreset(5000)
	if m.authorised || m.preset.Kind != "full_tank" || m.preset.VolumeML != nil {
		t.Fatalf("the restored full_tank preset must survive a keypad preset on an unauthorised point: authorised=%t preset=%+v", m.authorised, m.preset)
	}
}
