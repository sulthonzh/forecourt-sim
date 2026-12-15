// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"encoding/json"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// TestDispenserContractWire drives every request type of the
// dispenser contract (docs/contract/dispenser.md: twelve types)
// through the real dispenser port, pinning the routing fix: on a
// multi-dispenser station set_price, get_price and get_totals
// were unreachable before it, and no test drove any arm besides
// get_status and authorise (audit round 3, finding 1).
func TestDispenserContractWire(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	addrs := st.Addresses()
	disp := dial(t, addrs["dispenser"])

	ok := func(id, reqType string, data any) contract.ResponseData {
		resp := disp.request(id, reqType, data)
		var rd contract.ResponseData
		decodeData(t, resp, &rd)
		if !rd.OK {
			t.Fatalf("%s: %+v", reqType, rd.Error)
		}
		// state changes broadcast events to this port after the
		// response; consume them so the next request reads its own
		// response (the golden flow's discipline)
		disp.drain()
		return rd
	}
	into := func(rd contract.ResponseData, target any) {
		t.Helper()
		if err := json.Unmarshal(rd.Result, target); err != nil {
			t.Fatal(err)
		}
	}

	// 1. get_status: idle, nothing delivered
	rd := ok("d1", "request.get_status", contract.DispenserRef{Dispenser: "FP1"})
	var ds contract.DispenserStatus
	into(rd, &ds)
	if ds.Dispenser != "FP1" || ds.State != "IDLE" || len(ds.Nozzles) != 1 || ds.Nozzles[0].DeliveredML != 0 {
		t.Fatalf("get_status: %+v", ds)
	}

	// 2. set_price (a non-default price so the change is
	// observable end to end)
	var acc contract.AcceptedResult
	rd = ok("d2", "request.set_price", contract.PriceData{ProductID: "GAS95", UnitPriceMinor: 11000})
	into(rd, &acc)
	if !acc.Accepted {
		t.Fatalf("set_price: %+v", acc)
	}

	// 3. get_price reads it back
	var pr contract.PriceResult
	rd = ok("d3", "request.get_price", contract.NozzleRef{Nozzle: "FP1.1"})
	into(rd, &pr)
	if pr.ProductID != "GAS95" || pr.UnitPriceMinor != 11000 {
		t.Fatalf("get_price: %+v", pr)
	}

	// 4. get_totals before any delivery
	var tot contract.TotalsResult
	rd = ok("d4", "request.get_totals", contract.TotalsQuery{Nozzle: "FP1.1"})
	into(rd, &tot)
	if tot.VolumeTotalML != 0 || tot.AmountTotalMinor != 0 {
		t.Fatalf("get_totals: %+v", tot)
	}

	// 5. authorise with a volume preset
	rd = ok("d5", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	})
	into(rd, &acc)
	// a fresh authorise captures the live core price (fp.go:
	// "a fresh capture"), so the 11000 flows into the fill
	if !acc.Accepted || acc.UnitPriceMinor != 11000 {
		t.Fatalf("authorise: %+v", acc)
	}

	// 6. preset tightens the limit while authorised
	rd = ok("d6", "request.preset", contract.PresetData{
		FuellingPoint: "FP1",
		Preset:        &contract.Preset{Kind: "volume", VolumeML: volumePtr(5000)},
	})
	into(rd, &acc)
	if !acc.Accepted {
		t.Fatalf("preset: %+v", acc)
	}

	// 7. nozzle_up starts the fill
	rd = ok("d7", "request.nozzle_up", contract.FpRef{FuellingPoint: "FP1"})
	into(rd, &acc)
	if !acc.Accepted {
		t.Fatalf("nozzle_up: %+v", acc)
	}

	// 8. the clock completes the fill: the transaction arrives on
	// the dispenser port itself. The amount is the captured price
	// times volume, rounded half up: core.Amount(11000, 5000) =
	// 55000 minor.
	advance := int64(30000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	var txn contract.Transaction
	for {
		env := disp.readEventAny()
		if env.Type == "event.transaction" {
			decodeData(t, env, &txn)
			break
		}
	}
	if txn.VolumeML != 5000 || txn.AmountMinor != 55000 {
		t.Fatalf("dispenser transaction: %+v", txn)
	}

	// 9. stop after the fill (a no-op, still accepted)
	rd = ok("d8", "request.stop", contract.FpRef{FuellingPoint: "FP1"})
	into(rd, &acc)
	if !acc.Accepted {
		t.Fatalf("stop: %+v", acc)
	}

	// 10. nozzle_down returns the nozzle
	rd = ok("d9", "request.nozzle_down", contract.FpRef{FuellingPoint: "FP1"})
	into(rd, &acc)
	if !acc.Accepted {
		t.Fatalf("nozzle_down: %+v", acc)
	}

	// 11. get_totals carries the delivery
	rd = ok("d10", "request.get_totals", contract.TotalsQuery{Nozzle: "FP1.1"})
	into(rd, &tot)
	if tot.VolumeTotalML != 5000 || tot.AmountTotalMinor != 55000 {
		t.Fatalf("get_totals after the fill: %+v", tot)
	}

	// 12. clear acknowledges the delivered transaction
	rd = ok("d11", "request.clear", contract.FpRef{FuellingPoint: "FP1"})
	into(rd, &acc)
	if !acc.Accepted {
		t.Fatalf("clear: %+v", acc)
	}

	// 13. lock takes the dispenser offline, 14. unlock brings it back
	rd = ok("d12", "request.lock", contract.FpRef{FuellingPoint: "FP1"})
	into(rd, &acc)
	rd = ok("d13", "request.unlock", contract.FpRef{FuellingPoint: "FP1"})
	into(rd, &acc)
	rd = ok("d14", "request.get_status", contract.DispenserRef{Dispenser: "FP1"})
	into(rd, &ds)
	if ds.State != "IDLE" || ds.Nozzles[0].TransactionPending {
		t.Fatalf("get_status after unlock: %+v", ds)
	}

	// 15. an unknown dispenser on a known type answers not_found
	resp := disp.request("d15", "request.get_status", contract.DispenserRef{Dispenser: "FP9"})
	var rde contract.ResponseData
	decodeData(t, resp, &rde)
	if rde.OK || rde.Error == nil || rde.Error.Code != "not_found" {
		t.Fatalf("unknown dispenser: %+v", rde)
	}

	// 16. an explicit unknown dispenser id is not overridden by a
	// valid nozzle field: still not_found (gate round 2 finding 2)
	resp = disp.request("d16", "request.get_price", map[string]string{"dispenser": "FP9", "nozzle": "FP1.1"})
	decodeData(t, resp, &rde)
	if rde.OK || rde.Error == nil || rde.Error.Code != "not_found" {
		t.Fatalf("unknown dispenser with nozzle: %+v", rde)
	}
}
