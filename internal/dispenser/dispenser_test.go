// SPDX-License-Identifier: Apache-2.0
// Package dispenser adapts a fuelling-point machine to the standalone
// dispenser device contract over TCP (section 3.5 of the plan).
package dispenser

import (
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
	"github.com/sulthonzh/forecourt-sim/internal/fp"
)

func doc() contract.StationDocument {
	return contract.StationDocument{
		StationID: "stn-01",
		Name:      "Forecourt Sim Station One",
		Currency:  "IDR",
		Products: []contract.Product{
			{ID: "GAS95", Name: "Gasoline 95", UnitPriceMinor: 10000},
			{ID: "P6650", Name: "Test Grade", UnitPriceMinor: 6650},
		},
		Tanks: []contract.Tank{
			{ID: "T1", ProductID: "GAS95", CapacityML: 30000000, OpeningStockML: 20000000},
			{ID: "T6", ProductID: "P6650", CapacityML: 30000000, OpeningStockML: 20000000},
		},
		FuellingPoints: []contract.FuellingPoint{
			{ID: "FP1", Label: "1", Nozzles: []contract.Nozzle{{ID: "FP1.1", ProductID: "GAS95"}}},
			{ID: "FP6", Label: "6", Nozzles: []contract.Nozzle{{ID: "FP6.1", ProductID: "P6650"}}},
		},
	}
}

func epoch() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func setup(t *testing.T, rate int64) (*Dispenser, *core.Station, *clock.Clock) {
	t.Helper()
	st, err := core.Load(doc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(epoch(), 2027)
	return New("FP1", "FP1.1", st, clk, rate), st, clk
}

func tickN(d *Dispenser, n int) {
	for i := 0; i < n; i++ {
		d.FlowTick()
	}
}

func collect(t *testing.T, d *Dispenser) ([]contract.Transaction, []contract.Envelope) {
	t.Helper()
	var txns []contract.Transaction
	var others []contract.Envelope
	for _, ev := range d.TakeEvents() {
		if ev.Type == "event.transaction" {
			var txn contract.Transaction
			if err := jsonUnmarshal(ev.Data, &txn); err != nil {
				t.Fatal(err)
			}
			txns = append(txns, txn)
			continue
		}
		others = append(others, ev)
	}
	return txns, others
}

func volume(v contract.VolumeML) *contract.VolumeML     { return &v }
func amount(a contract.MinorUnits) *contract.MinorUnits { return &a }

func TestVolumePresetClampsExactly(t *testing.T) {
	d, _, _ := setup(t, 666)
	if _, err := d.Authorise(contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volume(10000)},
	}); err != nil {
		t.Fatal(err)
	}
	d.NozzleUp()
	tickN(d, 200)
	txns, _ := collect(t, d)
	if len(txns) != 1 || txns[0].VolumeML != 10000 {
		t.Fatalf("want one sale of exactly 10000 mL, got %+v", txns)
	}
	if txns[0].AmountMinor != 100000 {
		t.Fatalf("want amount 100000, got %d", txns[0].AmountMinor)
	}
}

func TestAmountPresetClamps(t *testing.T) {
	d, _, _ := setup(t, 666)
	if _, err := d.Authorise(contract.AuthoriseData{
		FuellingPoint: "FP1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "amount", AmountMinor: amount(100000)},
	}); err != nil {
		t.Fatal(err)
	}
	d.NozzleUp()
	tickN(d, 200)
	txns, _ := collect(t, d)
	if len(txns) != 1 || txns[0].VolumeML != 10000 || txns[0].AmountMinor != 100000 {
		t.Fatalf("want 10000 mL for amount 100000, got %+v", txns)
	}
}

func TestNonExactAmountPreset(t *testing.T) {
	st, err := core.Load(doc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(epoch(), 2027)
	d := New("FP6", "FP6.1", st, clk, 666)
	if _, err := d.Authorise(contract.AuthoriseData{
		FuellingPoint: "FP6", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "amount", AmountMinor: amount(82094)},
	}); err != nil {
		t.Fatal(err)
	}
	d.NozzleUp()
	tickN(d, 300)
	txns, _ := collect(t, d)
	// price 6650, amount 82094: the volume that lands there is 12345
	if len(txns) != 1 || txns[0].VolumeML != 12345 || txns[0].AmountMinor != 82094 {
		t.Fatalf("want 12345 mL for amount 82094 at price 6650, got %+v", txns)
	}
}

func TestInstantModeDeliversAtTheFirstTick(t *testing.T) {
	d, _, _ := setup(t, 666)
	d.SetFillMode("instant")
	if _, err := d.Authorise(contract.AuthoriseData{
		FuellingPoint: "FP1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volume(10000)},
	}); err != nil {
		t.Fatal(err)
	}
	d.NozzleUp()
	tickN(d, 1)
	txns, _ := collect(t, d)
	if len(txns) != 1 || txns[0].VolumeML != 10000 {
		t.Fatalf("instant must close on the first tick, got %+v", txns)
	}
}

func TestTotalsMonotonicAcrossTwoTransactions(t *testing.T) {
	d, _, _ := setup(t, 500)
	for i := 0; i < 2; i++ {
		if _, err := d.Authorise(contract.AuthoriseData{
			FuellingPoint: "FP1", UserID: "cashier-1",
			Preset: &contract.Preset{Kind: "volume", VolumeML: volume(5000)},
		}); err != nil {
			t.Fatal(err)
		}
		d.NozzleUp()
		tickN(d, 120)
		d.Clear()
		if _, err := d.Authorise(contract.AuthoriseData{
			FuellingPoint: "FP1", UserID: "cashier-1",
			Preset: &contract.Preset{Kind: "none"},
		}); err != nil {
			t.Fatal(err)
		}
		d.NozzleDown()
		d.Clear()
	}
	tot, err := d.GetTotals("FP1.1")
	if err != nil {
		t.Fatal(err)
	}
	if tot.VolumeTotalML != 10000 || tot.AmountTotalMinor != 100000 {
		t.Fatalf("want cumulative totals 10000 mL and 100000, got %+v", tot)
	}
}

func TestGetPriceAfterSetPrice(t *testing.T) {
	d, _, _ := setup(t, 666)
	if err := d.SetPrice(contract.PriceData{ProductID: "GAS95", UnitPriceMinor: 11000}); err != nil {
		t.Fatal(err)
	}
	res, err := d.GetPrice("FP1.1")
	if err != nil {
		t.Fatal(err)
	}
	if res.UnitPriceMinor != 11000 || res.ProductID != "GAS95" {
		t.Fatalf("want the new price back, got %+v", res)
	}
}

func TestDispenserStateEvents(t *testing.T) {
	d, _, _ := setup(t, 666)
	d.NozzleUp()
	_, others := collect(t, d)
	if len(others) == 0 || others[len(others)-1].Type != "event.dispenser_state" {
		t.Fatalf("nozzle up must emit event.dispenser_state, got %+v", others)
	}
	var st contract.DispenserStatus
	if err := jsonUnmarshal(others[len(others)-1].Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.Dispenser != "FP1" || st.State != "NOZZLE" || len(st.Nozzles) != 1 {
		t.Fatalf("dispenser status payload: %+v", st)
	}
}

func TestLockEmitsDeviceStatus(t *testing.T) {
	d, _, _ := setup(t, 666)
	if _, err := d.Lock(); err != nil {
		t.Fatal(err)
	}
	_, others := collect(t, d)
	found := false
	for _, ev := range others {
		if ev.Type == "event.device_status" {
			var ds contract.DeviceStatusData
			if err := jsonUnmarshal(ev.Data, &ds); err != nil {
				t.Fatal(err)
			}
			if ds.Device == "FP1" && ds.State == "OFFLINE" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("lock must emit event.device_status OFFLINE, got %+v", others)
	}
	if d.State() != "OFFLINE" {
		t.Fatalf("want OFFLINE, got %s", d.State())
	}
	if _, err := d.Unlock(); err != nil {
		t.Fatal(err)
	}
	if d.State() != "IDLE" {
		t.Fatalf("want IDLE after unlock, got %s", d.State())
	}
}

func TestFlowJitterRangeForSeed2027(t *testing.T) {
	clk := clock.New(epoch(), 2027)
	for i := 0; i < 50; i++ {
		if r := fp.Jitter(clk.Rng()); r < 646 || r > 686 {
			t.Fatalf("jitter out of range: %d", r)
		}
	}
}
