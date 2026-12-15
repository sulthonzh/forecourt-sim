// SPDX-License-Identifier: Apache-2.0
package fp

import (
	"math/rand"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// TestFlowTickAccountingProperties holds the fill accounting to its
// invariants over random inputs (audit round 2, finding 11): the carry
// is bounded, delivery is monotone and never passes the preset, and a
// volume preset closes at exactly core.Amount(price, delivered).
func TestFlowTickAccountingProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(2029))
	type prod struct {
		fp, nozzle string
		price      contract.MinorUnits
	}
	prods := []prod{{"FP1", "FP1.1", 10000}, {"FP4", "FP4.1", 6800}}
	for i := 0; i < 500; i++ {
		p := prods[i%len(prods)]
		rate := 1 + rng.Int63n(5000)
		presetML := contract.VolumeML(1 + rng.Int63n(rate*200))
		if i == 0 {
			rate, presetML = 1, 50 // the low-rate carry case
		}
		st, err := core.Load(doc(), "")
		if err != nil {
			t.Fatal(err)
		}
		clk := clock.New(epoch(), 2027)
		m := New(p.fp, p.nozzle, st, clk, rate)
		if _, err := m.Authorise(p.nozzle, contract.Preset{Kind: "volume", VolumeML: volume(presetML)}, "cashier-1"); err != nil {
			t.Fatal(err)
		}
		m.NozzleUp()
		if m.State() != "FILLING" {
			t.Fatalf("iteration %d: want FILLING, got %s", i, m.State())
		}
		prev := contract.VolumeML(0)
		for m.State() == "FILLING" {
			m.FlowTick()
			// drain only while the fill continues: the closing tick
			// emits the transaction event, which must survive for
			// the post-loop drain below
			if m.State() == "FILLING" {
				_ = m.TakeEvents()
			}
			if m.carry < 0 || m.carry >= 1000 {
				t.Fatalf("iteration %d: carry out of [0,1000): %d", i, m.carry)
			}
			if m.delivered < prev {
				t.Fatalf("iteration %d: delivered went backwards: %d after %d", i, m.delivered, prev)
			}
			prev = m.delivered
			if m.delivered > presetML {
				t.Fatalf("iteration %d: delivered %d passed the preset %d", i, m.delivered, presetML)
			}
		}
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
			t.Fatalf("iteration %d: no event.transaction after the fill closed", i)
		}
		if want := core.Amount(p.price, txn.VolumeML); txn.AmountMinor != want {
			t.Fatalf("iteration %d: amount %d != core.Amount(%d, %d) = %d", i, txn.AmountMinor, p.price, txn.VolumeML, want)
		}
	}
}
