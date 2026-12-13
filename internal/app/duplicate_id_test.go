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
