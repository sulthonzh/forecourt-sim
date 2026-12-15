// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"reflect"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// TestDeliveryBalancesAccumulateInInt64 pins the ledger walk of the
// delivery report to integer milli-litres (the repository rule: never
// floats for amounts); floats appear only at the wire encoding.
func TestDeliveryBalancesAccumulateInInt64(t *testing.T) {
	for _, name := range []string{"startVol", "endVol"} {
		field, ok := reflect.TypeOf(tankDelivery{}).FieldByName(name)
		if !ok {
			t.Fatalf("tankDelivery.%s is missing", name)
		}
		if field.Type.Kind() != reflect.Int64 {
			t.Fatalf("tankDelivery.%s must accumulate as int64, got %v", name, field.Type.Kind())
		}
	}
}

// TestDeliveryBalancesSurviveLargeTotals walks a ledger whose
// cumulative figures reach tens of milliards of mL: every start and
// end balance of the delivery report must come back exact.
func TestDeliveryBalancesSurviveLargeTotals(t *testing.T) {
	doc := stationDoc()
	doc.Tanks[0].CapacityML = 100_000_000_000
	doc.Tanks[0].OpeningStockML = 5_000_000_000
	g := newGaugeWithClock(t, doc)
	big := contract.VolumeML(10_000_000_000)
	for i := 0; i < 3; i++ {
		if err := g.core.Deliver("T1", big); err != nil {
			t.Fatal(err)
		}
	}
	ds := g.deliveriesFor("T1")
	if len(ds) != 3 {
		t.Fatalf("want 3 deliveries, got %d", len(ds))
	}
	for i, d := range ds {
		if int64(d.startVol) != int64(5_000_000_000)+int64(i)*int64(big) {
			t.Fatalf("delivery %d start: want %d, got %d",
				i+1, int64(5_000_000_000)+int64(i)*int64(big), int64(d.startVol))
		}
		if int64(d.endVol) != int64(5_000_000_000)+int64(i+1)*int64(big) {
			t.Fatalf("delivery %d end: want %d, got %d",
				i+1, int64(5_000_000_000)+int64(i+1)*int64(big), int64(d.endVol))
		}
	}
}
