// SPDX-License-Identifier: Apache-2.0
package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// defaultDoc mirrors contracts/v1/examples/station.json.
func defaultDoc() contract.StationDocument {
	return contract.StationDocument{
		StationID: "stn-01",
		Name:      "Forecourt Sim Station One",
		Currency:  "IDR",
		Products: []contract.Product{
			{ID: "GAS95", Name: "Gasoline 95", UnitPriceMinor: 10000},
			{ID: "GAS98", Name: "Gasoline 98", UnitPriceMinor: 12500},
			{ID: "DSL", Name: "Diesel", UnitPriceMinor: 6800},
		},
		Tanks: []contract.Tank{
			{ID: "T1", ProductID: "GAS95", CapacityML: 30000000, OpeningStockML: 20000000},
			{ID: "T2", ProductID: "GAS98", CapacityML: 25000000, OpeningStockML: 15000000},
			{ID: "T3", ProductID: "DSL", CapacityML: 20000000, OpeningStockML: 10000000},
		},
		FuellingPoints: []contract.FuellingPoint{
			{ID: "FP1", Label: "1", Nozzles: []contract.Nozzle{{ID: "FP1.1", ProductID: "GAS95"}}},
			{ID: "FP2", Label: "2", Nozzles: []contract.Nozzle{{ID: "FP2.1", ProductID: "GAS95"}}},
			{ID: "FP3", Label: "3", Nozzles: []contract.Nozzle{{ID: "FP3.1", ProductID: "GAS98"}}},
			{ID: "FP4", Label: "4", Nozzles: []contract.Nozzle{{ID: "FP4.1", ProductID: "DSL"}}},
		},
	}
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("want an error, got nil")
	}
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	t.Fatalf("error %v carries no code", err)
	return ""
}

func TestAmountTable(t *testing.T) {
	cases := []struct {
		price contract.MinorUnits
		ml    contract.VolumeML
		want  contract.MinorUnits
	}{
		{10000, 10000, 100000},
		{6650, 12345, 82094},
		{1235, 500, 618},
		{999, 1, 1},
		{0, 5000, 0},
	}
	for _, tc := range cases {
		if got := Amount(tc.price, tc.ml); got != tc.want {
			t.Fatalf("Amount(%d, %d): want %d, got %d", tc.price, tc.ml, tc.want, got)
		}
	}
}

// TestLoadRejectsEmptyNozzles: a fuelling point with no nozzles is a
// config error, not a panic later in the assembly.
func TestLoadRejectsEmptyNozzles(t *testing.T) {
	doc := defaultDoc()
	doc.FuellingPoints = append(doc.FuellingPoints, contract.FuellingPoint{ID: "FP5", Label: "5", Nozzles: nil})
	_, err := Load(doc, "")
	if err == nil {
		t.Fatal("an empty nozzles array must be a config error")
	}
	if codeOf(t, err) != "bad_config" {
		t.Fatalf("want bad_config, got %v", err)
	}
	if !strings.Contains(err.Error(), "FP5") {
		t.Fatalf("the error must name the fuelling point: %v", err)
	}
}

func TestOpeningLedger(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	ledger := s.Ledger()
	if len(ledger) != 3 {
		t.Fatalf("want 3 opening records, got %d", len(ledger))
	}
	for i, rec := range ledger {
		if rec.Kind != "opening" || rec.VolumeML != defaultDoc().Tanks[i].OpeningStockML {
			t.Fatalf("opening record %d: %+v", i, rec)
		}
	}
}

func TestDeliveryOverCapacity(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	err = s.Deliver("T1", 11000000)
	if codeOf(t, err) != "tank_capacity" {
		t.Fatalf("want tank_capacity, got %v", err)
	}
	if s.Stock("T1") != 20000000 {
		t.Fatalf("stock must not move on a failed delivery: %d", s.Stock("T1"))
	}
}

// TestInboundBoundsRejected: negative prices and non-positive
// deliveries answer bad_request and leave the state untouched.
func TestInboundBoundsRejected(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		act  func() error
	}{
		{"negative price", func() error { return s.SetPrice("GAS95", -1) }},
		{"zero delivery", func() error { return s.Deliver("T1", 0) }},
		{"negative delivery", func() error { return s.Deliver("T1", -5) }},
	}
	for _, tc := range cases {
		if err := tc.act(); codeOf(t, err) != "bad_request" {
			t.Fatalf("%s: want bad_request, got %v", tc.name, err)
		}
	}
	if s.Price("GAS95") != 10000 {
		t.Fatalf("the rejected price must not stick: %d", s.Price("GAS95"))
	}
	if s.Stock("T1") != 20000000 {
		t.Fatalf("the rejected delivery must not move the stock: %d", s.Stock("T1"))
	}
	for _, rec := range s.Ledger() {
		if rec.Kind == "delivery" {
			t.Fatalf("the rejected delivery must not write a ledger record: %+v", rec)
		}
	}
}

func TestDeliveryLedgerFile(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(defaultDoc(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Deliver("T1", 1000); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "ledger.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 ledger lines, got %d", len(lines))
	}
	var last contract.LedgerRecord
	if err := json.Unmarshal([]byte(lines[3]), &last); err != nil {
		t.Fatal(err)
	}
	if last.Kind != "delivery" || last.Tank != "T1" || last.VolumeML != 1000 {
		t.Fatalf("last record: %+v", last)
	}
	// a restore truncates the file to the restored records
	s.Restore(s.Ledger()[:3])
	raw, err = os.ReadFile(filepath.Join(dir, "ledger.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Split(strings.TrimSpace(string(raw)), "\n")) != 3 {
		t.Fatalf("restore must truncate the ledger file: %s", raw)
	}
}

func TestSale(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	txn := &contract.Transaction{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		VolumeML: 10000, AmountMinor: 100000, Ts: "2027-01-01T00:00:17.000Z",
	}
	if err := s.RecordSale(txn); err != nil {
		t.Fatal(err)
	}
	if got := s.Stock("T1"); got != 19990000 {
		t.Fatalf("want T1 stock 19990000, got %d", got)
	}
	tot := s.Totals("FP1.1")
	if tot.VolumeTotalML != 10000 || tot.AmountTotalMinor != 100000 {
		t.Fatalf("want totals 10000 mL and 100000, got %+v", tot)
	}
	ledger := s.Ledger()
	last := ledger[len(ledger)-1]
	if last.Kind != "sale" || last.Tank != "T1" || last.VolumeML != 10000 {
		t.Fatalf("sale ledger record: %+v", last)
	}
	if txn.TransactionID != 1 {
		t.Fatalf("want transaction id 1, got %d", txn.TransactionID)
	}
}

func TestRecordSaleClampsToStock(t *testing.T) {
	doc := defaultDoc()
	doc.Tanks[0].OpeningStockML = 1000
	s, err := Load(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	txn := &contract.Transaction{FuellingPoint: "FP1", Nozzle: "FP1.1", VolumeML: 10000}
	if err := s.RecordSale(txn); err != nil {
		t.Fatal(err)
	}
	if txn.VolumeML != 1000 {
		t.Fatalf("want clamped volume 1000, got %d", txn.VolumeML)
	}
	if s.Stock("T1") != 0 {
		t.Fatalf("want stock 0, got %d", s.Stock("T1"))
	}
	// the tank reads zero: another sale is refused
	err = s.RecordSale(&contract.Transaction{FuellingPoint: "FP1", Nozzle: "FP1.1", VolumeML: 500})
	if codeOf(t, err) != "stock_shortage" {
		t.Fatalf("want stock_shortage, got %v", err)
	}
}

func TestPriceSnapshot(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	price, err := s.Authorise("FP1", "FP1.1", contract.Preset{Kind: "volume", VolumeML: ptrVolume(10000)})
	if err != nil {
		t.Fatal(err)
	}
	if price != 10000 {
		t.Fatalf("want snapshot 10000, got %d", price)
	}
	s.SetPrice("GAS95", 11000)
	if s.Price("GAS95") != 11000 {
		t.Fatalf("want new price 11000, got %d", s.Price("GAS95"))
	}
	if s.Price("GAS95") == price {
		t.Fatal("snapshot must stay independent of the live price")
	}
}

func TestAuthoriseStockShortage(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Authorise("FP1", "FP1.1", contract.Preset{Kind: "volume", VolumeML: ptrVolume(25000000)})
	if codeOf(t, err) != "stock_shortage" {
		t.Fatalf("want stock_shortage, got %v", err)
	}
	if _, err := s.Authorise("FP1", "FP1.1", contract.Preset{Kind: "volume", VolumeML: ptrVolume(15000000)}); err != nil {
		t.Fatal(err)
	}
	// an open sale holds 15000000 of T1's stock
	s.SetOpenDelivered("T1", 15000000)
	_, err = s.Authorise("FP2", "FP2.1", contract.Preset{Kind: "volume", VolumeML: ptrVolume(15000000)})
	if codeOf(t, err) != "stock_shortage" {
		t.Fatalf("want stock_shortage with an open sale, got %v", err)
	}
	if _, err := s.Authorise("FP2", "FP2.1", contract.Preset{Kind: "volume", VolumeML: ptrVolume(5000000)}); err != nil {
		t.Fatalf("5000000 fits the available stock: %v", err)
	}
}

func TestAuthoriseUnknowns(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authorise("FP9", "FP9.1", contract.Preset{Kind: "none"}); codeOf(t, err) != "not_found" {
		t.Fatalf("unknown fuelling point: %v", err)
	}
	if _, err := s.Authorise("FP1", "FP3.1", contract.Preset{Kind: "none"}); codeOf(t, err) != "not_found" {
		t.Fatalf("nozzle of another point: %v", err)
	}
}

func TestTankLowAlarm(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	// T3: 10000000 opening, 10 percent of 20000000 capacity is 2000000
	txn := &contract.Transaction{FuellingPoint: "FP4", Nozzle: "FP4.1", VolumeML: 8000001, AmountMinor: 54400068}
	if err := s.RecordSale(txn); err != nil {
		t.Fatal(err)
	}
	alarms := s.TakeAlarms()
	if len(alarms) != 1 || alarms[0].Code != "tank_low" || alarms[0].Device != "T3" {
		t.Fatalf("want one tank_low alarm for T3, got %+v", alarms)
	}
	// a second sale below the threshold does not repeat the alarm
	if err := s.RecordSale(&contract.Transaction{FuellingPoint: "FP4", Nozzle: "FP4.1", VolumeML: 100}); err != nil {
		t.Fatal(err)
	}
	if len(s.TakeAlarms()) != 0 {
		t.Fatal("tank_low repeated below the threshold")
	}
}

// TestAlarmFidelitySurvivesSnapshotRestore: the lowSeen latch and the
// pending alarm queue ride the snapshot, so a restore neither re-fires
// tank_low nor loses a pending alarm.
func TestAlarmFidelitySurvivesSnapshotRestore(t *testing.T) {
	doc := defaultDoc()
	s, err := Load(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	// drive T3 below the threshold; the alarm stays pending (undrained)
	txn := &contract.Transaction{FuellingPoint: "FP4", Nozzle: "FP4.1", VolumeML: 8000001, AmountMinor: 54400068}
	if err := s.RecordSale(txn); err != nil {
		t.Fatal(err)
	}

	// restore into a fresh core from the snapshot
	restored, err := Load(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	restored.SetState(s.State())

	// the pending alarm survives exactly once (no duplicate)
	got := restored.TakeAlarms()
	if len(got) != 1 || got[0].Code != "tank_low" || got[0].Device != "T3" {
		t.Fatalf("restore must carry the pending alarm once, got %+v", got)
	}
	// and the lowSeen latch survives: a further sale must not re-fire
	if err := restored.RecordSale(&contract.Transaction{FuellingPoint: "FP4", Nozzle: "FP4.1", VolumeML: 100}); err != nil {
		t.Fatal(err)
	}
	if n := len(restored.TakeAlarms()); n != 0 {
		t.Fatalf("tank_low re-fired after restore: %d alarms", n)
	}
}

func ptrVolume(v contract.VolumeML) *contract.VolumeML { return &v }

// TestAuthoriseAtExactlyZeroAvailable: the authorisation gate refuses
// at available == 0 (stock exactly equals the open-sale draw). The
// boundary rides the subtraction path (stock - openSale), and preset
// "none" passes no volume guard, so only the avail <= 0 check can
// produce the answer - a mutant that relaxes it to avail < 0 would
// authorise here.
func TestAuthoriseAtExactlyZeroAvailable(t *testing.T) {
	s, err := Load(defaultDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	// T1 opens at 20000000 mL; the open sale holds all of it.
	s.SetOpenDelivered("T1", 20000000)
	if s.Available("T1") != 0 {
		t.Fatalf("precondition: available must be exactly 0, got %d", s.Available("T1"))
	}
	for _, tc := range []struct{ fp, nozzle string }{
		{"FP1", "FP1.1"},
		{"FP2", "FP2.1"},
	} {
		if _, err := s.Authorise(tc.fp, tc.nozzle, contract.Preset{Kind: "none"}); codeOf(t, err) != "stock_shortage" {
			t.Fatalf("%s/%s at available 0 must answer stock_shortage, got %v", tc.fp, tc.nozzle, err)
		}
	}
}

// TestImpliedVolumeHalfRemainderBoundary: (amount*1000 + price/2) /
// price rounds to nearest, so the exact half remainder is where the
// rounding term decides the millilitre. The exported ImpliedVolume is
// the path FlowTick's clamp rides (fp.go's limitVolume), so a dropped
// rounding term reaches the wire transaction volume.
func TestImpliedVolumeHalfRemainderBoundary(t *testing.T) {
	cases := []struct {
		amount contract.MinorUnits
		price  contract.MinorUnits
		want   contract.VolumeML
	}{
		// 10005 * 1000 = 10005000 = 1000*10000 + 5000: the exact
		// half remainder of price 10000. The rounding term lifts the
		// delivered volume to 1001; a mutant that drops it truncates
		// to 1000.
		{10005, 10000, 1001},
		// one below the boundary truncates: remainder 4000 < 5000.
		{10004, 10000, 1000},
		// exactly on the boundary with a smaller price: 155 * 1000 =
		// 155000 = 77*2000 + 1000, the exact half remainder of 2000:
		// rounds up to 78.
		{155, 2000, 78},
	}
	for _, tc := range cases {
		if got := ImpliedVolume(tc.amount, tc.price); got != tc.want {
			t.Fatalf("ImpliedVolume(%d, %d): want %d, got %d", tc.amount, tc.price, tc.want, got)
		}
	}
}
