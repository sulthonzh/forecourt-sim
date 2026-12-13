package app_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// reqEnv builds a request envelope with an explicit version (the v2
// rows of step 4 need V != 1); nil data means no data field.
func reqEnv(id, reqType string, v int, data any) contract.Envelope {
	var raw json.RawMessage
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			panic(err)
		}
		if string(b) == "null" {
			b = nil
		}
		raw = b
	}
	return contract.Envelope{V: v, Type: reqType, ID: id, Ts: "2027-01-01T00:00:00.000Z", Data: raw}
}

// decodeResponseData decodes a response envelope's data payload.
func decodeResponseData(t *testing.T, env contract.Envelope) contract.ResponseData {
	t.Helper()
	var rd contract.ResponseData
	if err := json.Unmarshal(env.Data, &rd); err != nil {
		t.Fatalf("response data: %v", err)
	}
	return rd
}

func errCodeOf(rd contract.ResponseData) string {
	if rd.Error == nil {
		return ""
	}
	return rd.Error.Code
}

// exchange writes one request envelope on a device connection and
// returns the response envelope, skipping any event frames broadcast
// in between (a device connection receives broadcast events too).
func exchange(t *testing.T, c net.Conn, br *bufio.Reader, env contract.Envelope) contract.Envelope {
	t.Helper()
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 8; i++ {
		got, err := server.ReadFrame(br)
		if err != nil {
			t.Fatalf("read after %s: %v", env.Type, err)
		}
		if got.Type == "response" {
			return got
		}
	}
	t.Fatalf("no response arrived for %s", env.Type)
	return contract.Envelope{}
}

// TestDispenserDuplicateIdResendsVerbatim: the duplicate of a stored
// dispenser request re-sends the original response bytes, same seq
// and ts (the fcc_test.go:197 pin, mirrored onto the device port).
func TestDispenserDuplicateIdResendsVerbatim(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	c := dialDev(t, st.Addresses()["dispenser"])
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	first := exchange(t, c, br, reqEnv("r1", "request.get_status", 1, contract.DispenserRef{Dispenser: "FP1"}))
	second := exchange(t, c, br, reqEnv("r1", "request.get_status", 1, contract.DispenserRef{Dispenser: "FP1"}))
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("duplicate id must re-send the stored response verbatim:\n%s\n%s", b1, b2)
	}
}

// TestPaymentDuplicateIdResendsVerbatim: the same pin on the payment
// port (the X2 survivor site).
func TestPaymentDuplicateIdResendsVerbatim(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	c := dialDev(t, st.Addresses()["payment"])
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	sale := contract.SaleData{Reference: "ref-r1", AmountMinor: 50000, Currency: "IDR", Method: "card"}
	first := exchange(t, c, br, reqEnv("r1", "request.sale", 1, sale))
	second := exchange(t, c, br, reqEnv("r1", "request.sale", 1, sale))
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("duplicate id must re-send the stored response verbatim:\n%s\n%s", b1, b2)
	}
}

// TestDispenserVersionGatePrecedesIdempotency: a v2 request whose id
// is stored must answer unsupported_version, not the stored response
// (the A2 survivor; the fcc order, gate then lookup).
func TestDispenserVersionGatePrecedesIdempotency(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	c := dialDev(t, st.Addresses()["dispenser"])
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	first := exchange(t, c, br, reqEnv("r1", "request.get_status", 1, contract.DispenserRef{Dispenser: "FP1"}))
	if rd := decodeResponseData(t, first); !rd.OK {
		t.Fatalf("setup get_status failed: %s", errCodeOf(rd))
	}
	gated := exchange(t, c, br, reqEnv("r1", "request.get_status", 2, contract.DispenserRef{Dispenser: "FP1"}))
	rd := decodeResponseData(t, gated)
	if rd.OK || gated.ID != "r1" || errCodeOf(rd) != "unsupported_version" {
		t.Fatalf("a v2 request with a stored id must answer unsupported_version, got ok=%t id=%q code=%q", rd.OK, gated.ID, errCodeOf(rd))
	}
}

// TestPaymentVersionGatePrecedesIdempotency: the same pin on the
// payment port.
func TestPaymentVersionGatePrecedesIdempotency(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	c := dialDev(t, st.Addresses()["payment"])
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	sale := contract.SaleData{Reference: "ref-r1", AmountMinor: 50000, Currency: "IDR", Method: "card"}
	first := exchange(t, c, br, reqEnv("r1", "request.sale", 1, sale))
	if rd := decodeResponseData(t, first); !rd.OK {
		t.Fatalf("setup sale failed: %s", errCodeOf(rd))
	}
	gated := exchange(t, c, br, reqEnv("r1", "request.sale", 2, sale))
	rd := decodeResponseData(t, gated)
	if rd.OK || gated.ID != "r1" || errCodeOf(rd) != "unsupported_version" {
		t.Fatalf("a v2 request with a stored id must answer unsupported_version, got ok=%t id=%q code=%q", rd.OK, gated.ID, errCodeOf(rd))
	}
}

// TestReplayEntryPointsAnswerDuplicateIdsFromTheStore: the replay
// engine's dispenser and payment entry points answer a duplicate id
// from the connection memory exactly like the live path (no
// re-dispatch, no re-apply), and gate a wrong version before the
// store.
func TestReplayEntryPointsAnswerDuplicateIdsFromTheStore(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	mem := server.NewConnMemory()

	// dispenser: the duplicate authorise must not re-apply
	first, _ := st.Dispense(reqEnv("d1", "request.authorise", 1, contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}), mem)
	if rd := decodeResponseData(t, *first); !rd.OK {
		t.Fatalf("setup authorise failed: %s", errCodeOf(rd))
	}
	second, events := st.Dispense(reqEnv("d1", "request.authorise", 1, contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-2",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(20000)},
	}), mem)
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("replay duplicate id must re-send the stored response verbatim:\n%s\n%s", b1, b2)
	}
	if len(events) != 0 {
		t.Fatalf("the duplicate must emit no events, got %d", len(events))
	}
	status, _ := st.Dispense(reqEnv("d2", "request.get_status", 1, contract.DispenserRef{Dispenser: "FP1"}), mem)
	srd := decodeResponseData(t, *status)
	var ds contract.DispenserStatus
	if err := json.Unmarshal(srd.Result, &ds); err != nil {
		t.Fatalf("dispenser status decode: %v", err)
	}
	if len(ds.Nozzles) != 1 || ds.Nozzles[0].UserID != "cashier-1" {
		t.Fatalf("the duplicate must not re-apply: the nozzle user is %q, want cashier-1", ds.Nozzles[0].UserID)
	}

	// payment: the duplicate sale must not open a second dialog
	pfirst, _ := st.Pay(reqEnv("p1", "request.sale", 1, contract.SaleData{
		Reference: "ref-p1", AmountMinor: 50000, Currency: "IDR", Method: "card",
	}), mem)
	if rd := decodeResponseData(t, *pfirst); !rd.OK {
		t.Fatalf("setup sale failed: %s", errCodeOf(rd))
	}
	psecond, pevents := st.Pay(reqEnv("p1", "request.sale", 1, contract.SaleData{
		Reference: "ref-p1", AmountMinor: 99000, Currency: "IDR", Method: "card",
	}), mem)
	pb1, _ := json.Marshal(pfirst)
	pb2, _ := json.Marshal(psecond)
	if !bytes.Equal(pb1, pb2) {
		t.Fatalf("replay duplicate id must re-send the stored response verbatim:\n%s\n%s", pb1, pb2)
	}
	if len(pevents) != 0 {
		t.Fatalf("the duplicate must emit no events, got %d", len(pevents))
	}

	// a wrong-version replay is gated before the store
	v2, _ := st.Dispense(reqEnv("d1", "request.get_status", 2, contract.DispenserRef{Dispenser: "FP1"}), mem)
	rd := decodeResponseData(t, *v2)
	if rd.OK || errCodeOf(rd) != "unsupported_version" {
		t.Fatalf("a v2 replay with a stored id must answer unsupported_version, got ok=%t code=%q", rd.OK, errCodeOf(rd))
	}
	pv2, _ := st.Pay(reqEnv("p1", "request.sale", 2, contract.SaleData{
		Reference: "ref-p1", AmountMinor: 50000, Currency: "IDR", Method: "card",
	}), mem)
	prd := decodeResponseData(t, *pv2)
	if prd.OK || errCodeOf(prd) != "unsupported_version" {
		t.Fatalf("a v2 replay with a stored id must answer unsupported_version, got ok=%t code=%q", prd.OK, errCodeOf(prd))
	}
}
