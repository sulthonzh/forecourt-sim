// SPDX-License-Identifier: Apache-2.0
package payment

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

func jsonUnmarshal(raw json.RawMessage, into any) error { return json.Unmarshal(raw, into) }

// Terminal is one semi-integrated payment device: a card machine
// (idle, awaiting_card, processing, approved, declined, unknown,
// reversed) and a QRIS dialog machine (presented, scanned, pending,
// settled, expired, failed) sharing one state register per reference.
// Timers run on the virtual clock, so replays land identically.
//
// Device connection goroutines, control actions and the timer
// callbacks inside clock Advance all touch the terminal, so every
// exported method and every timer callback takes mu. The clock never
// holds its lock while running callbacks, so the lock order
// terminal, then clock has no cycle.
type Terminal struct {
	clk *clock.Clock
	mu  sync.Mutex

	state     string
	reference string
	amount    contract.MinorUnits
	method    string
	outcome   string // scenario-picked outcome; empty means the default (approved)
	saleTimer func()

	qrState  string
	qrAmount contract.MinorUnits
	qrTimer  func()
	qrDue    int64
	saleDue  int64

	events []contract.Envelope
}

// New returns a terminal bound to a virtual clock.
func New(clk *clock.Clock) *Terminal {
	return &Terminal{clk: clk, state: "idle", qrState: ""}
}

// State is the card machine state (or the QRIS dialog state while a
// QRIS dialog is the active surface).
func (t *Terminal) State() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.qrState != "" {
		return t.qrState
	}
	return t.state
}

// TakeEvents drains queued event envelopes.
func (t *Terminal) TakeEvents() []contract.Envelope {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.events
	t.events = nil
	return out
}

func (t *Terminal) now() string { return t.clk.Now().UTC().Format(contract.TsLayout) }

// emit queues an envelope; the caller holds mu.
func (t *Terminal) emit(msgType string, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	t.events = append(t.events, contract.Envelope{V: 1, Type: msgType, Ts: t.now(), Data: b})
}

// Sale opens a card dialog (idle -> awaiting_card) and arms the result
// timeout (default 30000 ms of virtual time). A dialog that reached a
// final state (approved, declined, unknown, reversed) accepts a new
// sale, the way the QRIS surface re-opens after settled, failed and
// expired; only an open dialog refuses.
func (t *Terminal) Sale(data contract.SaleData) (contract.SaleAccepted, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state == "awaiting_card" || t.state == "processing" {
		return contract.SaleAccepted{}, &cardError{code: contract.CodeBadRequest, msg: "terminal is busy"}
	}
	t.state = "awaiting_card"
	t.reference = data.Reference
	t.amount = data.AmountMinor
	t.method = data.Method
	t.outcome = ""
	if t.saleTimer != nil {
		t.saleTimer()
	}
	t.saleDue = t.clk.Nanos() + 30000000000
	t.saleTimer = t.clk.After(30000000000, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		// result timeout with no card and no outcome: unknown
		if t.state == "awaiting_card" || t.state == "processing" {
			t.state = "unknown"
			t.emit("event.payment_result", contract.PaymentResultData{
				Reference: t.reference, Outcome: "timeout_unknown",
				AmountMinor: t.amount, Method: t.method,
			})
		}
	})
	return contract.SaleAccepted{Accepted: true, TerminalID: "term-01", ResultTimeoutMS: 30000}, nil
}

// CardInserted moves awaiting_card to processing and arms the default
// approval (3000 ms of virtual time; a scenario outcome overrides it).
func (t *Terminal) CardInserted(reference string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != "awaiting_card" || reference != t.reference {
		return &cardError{code: contract.CodeBadRequest, msg: "no awaiting card dialog for " + reference}
	}
	t.state = "processing"
	t.clk.After(3000000000, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.state != "processing" {
			return
		}
		outcome := t.outcome
		if outcome == "" {
			outcome = "approved"
		}
		t.state = outcome // approved or declined
		t.emit("event.payment_result", contract.PaymentResultData{
			Reference: t.reference, Outcome: outcome,
			AmountMinor: t.amount, Method: t.method,
		})
	})
	return nil
}

// Exported is the serializable terminal state for snapshots.
type Exported struct {
	State     string `json:"state"`
	Reference string `json:"reference"`
	Method    string `json:"method"`
	Outcome   string `json:"outcome"`
	Amount    int64  `json:"amount"`
	SaleDue   int64  `json:"sale_due"`
	QRState   string `json:"qr_state"`
	QRRef     string `json:"qr_ref"`
	QRAmount  int64  `json:"qr_amount"`
	QRDue     int64  `json:"qr_due"`
}

// Export captures the terminal state (snapshot support).
func (t *Terminal) Export() Exported {
	t.mu.Lock()
	defer t.mu.Unlock()
	return Exported{
		State: t.state, Reference: t.reference, Method: t.method, Outcome: t.outcome,
		Amount: int64(t.amount), SaleDue: t.saleDue,
		QRState: t.qrState, QRRef: t.reference, QRAmount: int64(t.qrAmount), QRDue: t.qrDue,
	}
}

// Import restores the terminal state and re-arms its timers.
func (t *Terminal) Import(e Exported) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state = e.State
	t.reference = e.Reference
	t.method = e.Method
	t.outcome = e.Outcome
	t.amount = contract.MinorUnits(e.Amount)
	if t.saleTimer != nil {
		t.saleTimer()
		t.saleTimer = nil
	}
	t.saleDue = e.SaleDue
	if t.saleDue > t.clk.Nanos() {
		due := t.saleDue
		t.saleTimer = t.clk.After(time.Duration(due-t.clk.Nanos()), func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.state == "awaiting_card" || t.state == "processing" {
				t.state = "unknown"
				t.emit("event.payment_result", contract.PaymentResultData{
					Reference: t.reference, Outcome: "timeout_unknown",
					AmountMinor: t.amount, Method: t.method,
				})
			}
		})
	}
	t.qrState = e.QRState
	t.qrAmount = contract.MinorUnits(e.QRAmount)
	if t.qrTimer != nil {
		t.qrTimer()
		t.qrTimer = nil
	}
	t.qrDue = e.QRDue
	if t.qrDue > t.clk.Nanos() {
		due := t.qrDue
		t.qrTimer = t.clk.After(time.Duration(due-t.clk.Nanos()), func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.qrState == "presented" || t.qrState == "scanned" || t.qrState == "pending" {
				t.qrState = "expired"
				t.emit("event.qris_status", contract.QRISStatusData{
					Reference: t.reference, State: "expired", AmountMinor: t.qrAmount,
				})
			}
		})
	}
}

// SetOutcome pins the scenario outcome (approved, declined) for the
// active dialog; on a pending QRIS dialog it resolves at once.
func (t *Terminal) SetOutcome(reference, outcome string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if outcome != "approved" && outcome != "declined" {
		return &cardError{code: contract.CodeBadRequest, msg: "outcome must be approved or declined"}
	}
	if t.qrState == "pending" && reference == t.reference {
		if t.qrTimer != nil {
			t.qrTimer()
			t.qrTimer = nil
		}
		if outcome == "approved" {
			t.qrState = "settled"
		} else {
			t.qrState = "failed"
		}
		t.emit("event.qris_status", contract.QRISStatusData{
			Reference: reference, State: t.qrState, AmountMinor: t.qrAmount,
		})
		return nil
	}
	if reference != t.reference {
		return &cardError{code: contract.CodeNotFound, Message: "unknown reference"}
	}
	t.outcome = outcome
	return nil
}

// Status reports the state of one reference.
func (t *Terminal) Status(reference string) (contract.StatusResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if reference != t.reference {
		return contract.StatusResult{}, &cardError{code: contract.CodeNotFound, Message: "unknown reference"}
	}
	if t.qrState != "" {
		return contract.StatusResult{Reference: reference, State: t.qrState}, nil
	}
	return contract.StatusResult{Reference: reference, State: t.state}, nil
}

// Reversal resolves an unknown outcome (reversed); everywhere else it
// is refused.
func (t *Terminal) Reversal(reference string) (contract.ReversalResultData, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state != "unknown" || reference != t.reference {
		return contract.ReversalResultData{}, &cardError{code: contract.CodeBadRequest, msg: "reversal needs an unknown outcome"}
	}
	t.state = "reversed"
	t.emit("event.reversal_result", contract.ReversalResultData{Reference: reference, Outcome: "reversed"})
	return contract.ReversalResultData{Reference: reference, Outcome: "reversed"}, nil
}

// QRPresent opens a QRIS merchant-presented dialog with the
// placeholder string and a 300000 ms virtual expiry.
func (t *Terminal) QRPresent(data contract.QRPresentData) (contract.QRPresentResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.qrState != "" && t.qrState != "settled" && t.qrState != "failed" && t.qrState != "expired" {
		return contract.QRPresentResult{}, &cardError{code: contract.CodeBadRequest, msg: "a QRIS dialog is already open"}
	}
	t.qrState = "presented"
	t.reference = data.Reference
	t.qrAmount = data.AmountMinor
	t.emit("event.qris_status", contract.QRISStatusData{
		Reference: data.Reference, State: "presented", AmountMinor: data.AmountMinor,
	})
	if t.qrTimer != nil {
		t.qrTimer()
	}
	t.qrDue = t.clk.Nanos() + 300000000000
	t.qrTimer = t.clk.After(300000000000, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.qrState == "presented" || t.qrState == "scanned" || t.qrState == "pending" {
			t.qrState = "expired"
			t.emit("event.qris_status", contract.QRISStatusData{
				Reference: data.Reference, State: "expired", AmountMinor: t.qrAmount,
			})
		}
	})
	return contract.QRPresentResult{
		Accepted:  true,
		QRString:  "QRIS-SIM-" + data.Reference,
		ExpiresAt: t.clk.Now().Add(300 * time.Second).UTC().Format(contract.TsLayout),
	}, nil
}

// QRScan moves the dialog presented -> scanned -> pending.
func (t *Terminal) QRScan(reference string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.qrState != "presented" || reference != t.reference {
		return &cardError{code: contract.CodeBadRequest, msg: "no presented dialog for " + reference}
	}
	t.qrState = "scanned"
	t.emit("event.qris_status", contract.QRISStatusData{
		Reference: reference, State: "scanned", AmountMinor: t.qrAmount,
	})
	t.qrState = "pending"
	t.emit("event.qris_status", contract.QRISStatusData{
		Reference: reference, State: "pending", AmountMinor: t.qrAmount,
	})
	return nil
}

// cardError carries a wire error code.
type cardError struct {
	code    string
	msg     string
	Message string
}

func (e *cardError) Error() string {
	if e.Message != "" {
		return e.code + ": " + e.Message
	}
	return e.code + ": " + e.msg
}
