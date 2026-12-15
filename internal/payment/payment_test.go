// SPDX-License-Identifier: Apache-2.0
// Package payment holds the semi-integrated card terminal and the QRIS
// state machines (section 3.6).
package payment

import (
	"sync"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

func epoch() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func newTerminal() (*Terminal, *clock.Clock) {
	clk := clock.New(epoch(), 2027)
	return New(clk), clk
}

func saleData() contract.SaleData {
	return contract.SaleData{Reference: "pay-1", AmountMinor: 100000, Currency: "IDR", Method: "card"}
}

func eventsOf(t *testing.T, term *Terminal, wantType string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range term.TakeEvents() {
		if ev.Type != wantType {
			continue
		}
		var data map[string]any
		if err := jsonUnmarshal(ev.Data, &data); err != nil {
			t.Fatal(err)
		}
		out = append(out, data)
	}
	return out
}

func TestCardApprovedByDefault(t *testing.T) {
	term, clk := newTerminal()
	acc, err := term.Sale(saleData())
	if err != nil {
		t.Fatal(err)
	}
	if !acc.Accepted || acc.TerminalID == "" || acc.ResultTimeoutMS != 30000 {
		t.Fatalf("sale acceptance: %+v", acc)
	}
	if term.State() != "awaiting_card" {
		t.Fatalf("want awaiting_card, got %s", term.State())
	}
	if err := term.CardInserted("pay-1"); err != nil {
		t.Fatal(err)
	}
	if term.State() != "processing" {
		t.Fatalf("want processing, got %s", term.State())
	}
	if err := clk.Advance(3000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if term.State() != "approved" {
		t.Fatalf("want approved, got %s", term.State())
	}
	evs := eventsOf(t, term, "event.payment_result")
	if len(evs) != 1 || evs[0]["outcome"] != "approved" {
		t.Fatalf("want one approved payment_result, got %+v", evs)
	}
	res, err := term.Status("pay-1")
	if err != nil || res.State != "approved" {
		t.Fatalf("status: %+v %v", res, err)
	}
}

func TestCardDeclinedByScenarioOutcome(t *testing.T) {
	term, clk := newTerminal()
	if _, err := term.Sale(saleData()); err != nil {
		t.Fatal(err)
	}
	if err := term.SetOutcome("pay-1", "declined"); err != nil {
		t.Fatal(err)
	}
	if err := term.CardInserted("pay-1"); err != nil {
		t.Fatal(err)
	}
	if err := clk.Advance(3000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if term.State() != "declined" {
		t.Fatalf("want declined, got %s", term.State())
	}
	evs := eventsOf(t, term, "event.payment_result")
	if len(evs) != 1 || evs[0]["outcome"] != "declined" {
		t.Fatalf("want one declined payment_result, got %+v", evs)
	}
}

func TestCardTimeoutUnknown(t *testing.T) {
	term, clk := newTerminal()
	if _, err := term.Sale(saleData()); err != nil {
		t.Fatal(err)
	}
	if err := clk.Advance(30000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if term.State() != "unknown" {
		t.Fatalf("want unknown, got %s", term.State())
	}
	evs := eventsOf(t, term, "event.payment_result")
	if len(evs) != 1 || evs[0]["outcome"] != "timeout_unknown" {
		t.Fatalf("want timeout_unknown, got %+v", evs)
	}
	res, err := term.Status("pay-1")
	if err != nil || res.State != "unknown" {
		t.Fatalf("status: %+v %v", res, err)
	}
}

func TestReversalAfterTimeout(t *testing.T) {
	term, clk := newTerminal()
	if _, err := term.Sale(saleData()); err != nil {
		t.Fatal(err)
	}
	if err := clk.Advance(30000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	res, err := term.Reversal("pay-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "reversed" || res.Reference != "pay-1" {
		t.Fatalf("reversal result: %+v", res)
	}
	if term.State() != "reversed" {
		t.Fatalf("want reversed, got %s", term.State())
	}
	evs := eventsOf(t, term, "event.reversal_result")
	if len(evs) != 1 || evs[0]["outcome"] != "reversed" {
		t.Fatalf("want one reversal_result, got %+v", evs)
	}
	// a second reversal is refused
	if _, err := term.Reversal("pay-1"); err == nil {
		t.Fatal("reversal outside unknown must be refused")
	}
}

func TestQRHappyPath(t *testing.T) {
	term, clk := newTerminal()
	res, err := term.QRPresent(contract.QRPresentData{Reference: "pay-2", AmountMinor: 50000, Currency: "IDR"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Accepted || res.QRString != "QRIS-SIM-pay-2" {
		t.Fatalf("qr present result: %+v", res)
	}
	if err := term.QRScan("pay-2"); err != nil {
		t.Fatal(err)
	}
	if err := term.SetOutcome("pay-2", "approved"); err != nil {
		t.Fatal(err)
	}
	// let the expiry timer of the sale leg never fire; advance a bit
	if err := clk.Advance(1000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if term.State() != "settled" {
		t.Fatalf("want settled, got %s", term.State())
	}
	evs := eventsOf(t, term, "event.qris_status")
	var states []any
	for _, e := range evs {
		states = append(states, e["state"])
	}
	if len(states) != 4 || states[0] != "presented" || states[1] != "scanned" || states[2] != "pending" || states[3] != "settled" {
		t.Fatalf("want presented, scanned, pending, settled, got %+v", states)
	}
}

func TestQRExpiry(t *testing.T) {
	term, clk := newTerminal()
	if _, err := term.QRPresent(contract.QRPresentData{Reference: "pay-3", AmountMinor: 1, Currency: "IDR"}); err != nil {
		t.Fatal(err)
	}
	if err := clk.Advance(300000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if term.State() != "expired" {
		t.Fatalf("want expired, got %s", term.State())
	}
	evs := eventsOf(t, term, "event.qris_status")
	if len(evs) == 0 || evs[len(evs)-1]["state"] != "expired" {
		t.Fatalf("want an expired qris_status, got %+v", evs)
	}
}

func TestQRDeclined(t *testing.T) {
	term, _ := newTerminal()
	if _, err := term.QRPresent(contract.QRPresentData{Reference: "pay-4", AmountMinor: 1, Currency: "IDR"}); err != nil {
		t.Fatal(err)
	}
	if err := term.QRScan("pay-4"); err != nil {
		t.Fatal(err)
	}
	term.TakeEvents()
	if err := term.SetOutcome("pay-4", "declined"); err != nil {
		t.Fatal(err)
	}
	if term.State() != "failed" {
		t.Fatalf("want failed, got %s", term.State())
	}
}

func TestEveryEventCarriesTheAmount(t *testing.T) {
	term, clk := newTerminal()
	if _, err := term.Sale(saleData()); err != nil {
		t.Fatal(err)
	}
	if err := term.CardInserted("pay-1"); err != nil {
		t.Fatal(err)
	}
	if err := clk.Advance(3000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	for _, ev := range term.TakeEvents() {
		var data map[string]any
		if err := jsonUnmarshal(ev.Data, &data); err != nil {
			t.Fatal(err)
		}
		if _, ok := data["amount_minor"]; !ok {
			t.Fatalf("%s carries no amount_minor: %+v", ev.Type, data)
		}
	}
}

// TestTerminalSurvivesConcurrentAdvance advances the clock (the timer
// callback mutates the terminal) while another goroutine reads and
// drains it, the way the control plane and the wall driver overlap in
// real mode. Under -race this fails on any unsynchronized terminal
// field.
func TestTerminalSurvivesConcurrentAdvance(t *testing.T) {
	term, clk := newTerminal()
	if _, err := term.Sale(saleData()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var result []contract.Envelope
	var adv sync.WaitGroup
	adv.Add(1)
	go func() {
		defer adv.Done()
		defer close(done)
		// 50 s of virtual time crosses the 30 s result timeout
		for i := 0; i < 5000; i++ {
			if err := clk.Advance(10 * time.Millisecond); err != nil {
				t.Errorf("advance %d: %v", i, err)
				return
			}
		}
	}()
	for {
		select {
		case <-done:
			result = append(result, term.TakeEvents()...)
			_ = term.State()
			_, _ = term.Status("pay-1")
			_ = term.Export()
			var fired []map[string]any
			for _, ev := range result {
				if ev.Type != "event.payment_result" {
					continue
				}
				var data map[string]any
				if err := jsonUnmarshal(ev.Data, &data); err != nil {
					t.Fatal(err)
				}
				fired = append(fired, data)
			}
			if len(fired) != 1 || fired[0]["outcome"] != "timeout_unknown" {
				t.Fatalf("want one timeout_unknown result, got %+v", fired)
			}
			adv.Wait()
			return
		default:
			_ = term.State()
			_, _ = term.Status("pay-1")
			_ = term.Export()
			result = append(result, term.TakeEvents()...)
		}
	}
}

// TestSecondSaleAfterOutcome opens a second card dialog after the
// first reached a final state; the QRIS path re-opens the same way
// after settled, failed and expired. The terminal must not need a
// reset between sales, and an open dialog must still refuse a sale.
func TestSecondSaleAfterOutcome(t *testing.T) {
	term, clk := newTerminal()
	if _, err := term.Sale(saleData()); err != nil {
		t.Fatal(err)
	}
	if err := term.CardInserted("pay-1"); err != nil {
		t.Fatal(err)
	}
	if err := clk.Advance(3000 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if term.State() != "approved" {
		t.Fatalf("want approved, got %s", term.State())
	}
	acc, err := term.Sale(contract.SaleData{Reference: "pay-2", AmountMinor: 50000, Currency: "IDR", Method: "card"})
	if err != nil {
		t.Fatalf("second sale after approved: %v", err)
	}
	if !acc.Accepted {
		t.Fatal("second sale not accepted")
	}
	if term.State() != "awaiting_card" {
		t.Fatalf("want awaiting_card, got %s", term.State())
	}
	if _, err := term.Sale(saleData()); err == nil {
		t.Fatal("a sale while awaiting_card must be refused")
	}
}
