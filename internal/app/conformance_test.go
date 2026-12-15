// SPDX-License-Identifier: Apache-2.0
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

// The wave-2b conformance matrix: 3 surfaces x 6 request shapes x
// {live, replay}. Helpers below move here from the deleted
// duplicate_id_test.go unchanged.

// reqEnv builds a request envelope with an explicit version (the v2
// rows need V != 1); nil data means no data field.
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

// session is one surface conversation: a live session holds one
// connection (so the server-side per-connection idempotency memory is
// shared across its calls), a replay session holds one connection
// memory (so the replay-side store is shared) and counts the events
// each call produced, so the duplicate cells can assert a duplicate
// emits none (the step-5 coverage).
type session struct {
	call       func(t *testing.T, env contract.Envelope) contract.Envelope
	lastEvents int
	replay     bool
	done       func()
	// advance moves the station's manual clock one second (nil on
	// sessions without a station handle); the duplicate cell uses it
	// so the verbatim comparison pins the ts byte too.
	advance func()
}

// openSession binds the matrix cell's path to the surface's real
// entries: live = the surface's TCP port (the fcc listener for the
// controller - the address key is "fcc", not the surface name - and
// the device ports for dispenser and payment), always driven through
// dialDev and exchange, because an in-process Handle(nil, ...) call
// would bypass the TCP path where step 6 installs the recording
// (exchange already skips the broadcast event frames a controller
// connection receives); replay = fcc Process or st.Dispense/st.Pay,
// exactly what internal/recording calls.
func openSession(t *testing.T, st *app.Station, surface, path string) *session {
	t.Helper()
	mem := server.NewConnMemory()
	switch {
	case surface == "controller" && path == "replay":
		sess := &session{replay: true}
		sess.advance = func() { _ = st.Clock().Advance(time.Second) }
		sess.call = func(t *testing.T, env contract.Envelope) contract.Envelope {
			t.Helper()
			resp, evts := st.FCC().Process(mem, env)
			sess.lastEvents = len(evts)
			if resp == nil {
				t.Fatalf("process %s returned no response", env.Type)
			}
			return *resp
		}
		return sess
	case path == "live":
		addr := st.Addresses()["fcc"]
		if surface != "controller" {
			addr = st.Addresses()[surface]
		}
		c := dialDev(t, addr)
		br := bufio.NewReader(c)
		return &session{
			call: func(t *testing.T, env contract.Envelope) contract.Envelope {
				t.Helper()
				return exchange(t, c, br, env)
			},
			done:    func() { _ = c.Close() },
			advance: func() { _ = st.Clock().Advance(time.Second) },
		}
	default:
		call := st.Dispense
		if surface == "payment" {
			call = st.Pay
		}
		sess := &session{replay: true}
		sess.advance = func() { _ = st.Clock().Advance(time.Second) }
		sess.call = func(t *testing.T, env contract.Envelope) contract.Envelope {
			t.Helper()
			resp, evts := call(env, mem)
			sess.lastEvents = len(evts)
			if resp == nil {
				t.Fatalf("%s returned no response", env.Type)
			}
			return *resp
		}
		return sess
	}
}

// stateRequest is the surface's state-moving request: authorise on
// the controller and dispenser surfaces (the fcc_test.go model), sale
// on the payment surface. user seeds the authorise user; amountMinor
// the sale amount; v the envelope version.
func stateRequest(surface, id, user string, amountMinor contract.MinorUnits, v int) contract.Envelope {
	switch surface {
	case "controller", "dispenser":
		return reqEnv(id, "request.authorise", v, contract.AuthoriseData{
			FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: user,
			Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
		})
	default:
		return reqEnv(id, "request.sale", v, contract.SaleData{
			Reference: "ref-" + id, AmountMinor: amountMinor, Currency: "IDR", Method: "card",
		})
	}
}

// statusRequest reads back the state the first authorise landed, for
// the re-apply check. The payment surface has no reader here: its
// second dispatch refuses with terminal-is-busy, so the verbatim
// comparison alone proves the store answered.
func statusRequest(surface, id string) (contract.Envelope, bool) {
	switch surface {
	case "controller":
		return reqEnv(id, "request.get_fp", 1, contract.FpRef{FuellingPoint: "FP1"}), true
	case "dispenser":
		return reqEnv(id, "request.get_status", 1, contract.DispenserRef{Dispenser: "FP1"}), true
	default:
		return contract.Envelope{}, false
	}
}

// stateUser decodes the authorise user out of a status response.
func stateUser(t *testing.T, surface string, resp contract.Envelope) string {
	t.Helper()
	rd := decodeResponseData(t, resp)
	if !rd.OK {
		t.Fatalf("status request failed: %s", errCodeOf(rd))
	}
	switch surface {
	case "controller":
		var fs contract.FpStatus
		if err := json.Unmarshal(rd.Result, &fs); err != nil {
			t.Fatalf("fp status decode: %v", err)
		}
		return fs.UserID
	default:
		var ds contract.DispenserStatus
		if err := json.Unmarshal(rd.Result, &ds); err != nil {
			t.Fatalf("dispenser status decode: %v", err)
		}
		if len(ds.Nozzles) != 1 {
			t.Fatalf("dispenser status carries %d nozzles", len(ds.Nozzles))
		}
		return ds.Nozzles[0].UserID
	}
}

// assertVerbatim compares two response envelopes by full envelope
// bytes: same id, same seq, same ts, same data.
func assertVerbatim(t *testing.T, first, second contract.Envelope) {
	t.Helper()
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("duplicate id must re-send the stored response verbatim:\n%s\n%s", b1, b2)
	}
}

// assertCode asserts one negative answer: not ok, the id echoed, the
// named error code.
func assertCode(t *testing.T, resp contract.Envelope, id, code string) {
	t.Helper()
	rd := decodeResponseData(t, resp)
	if rd.OK || resp.ID != id || errCodeOf(rd) != code {
		t.Fatalf("want ok=false id=%q code=%s, got ok=%t id=%q code=%q", id, code, rd.OK, resp.ID, errCodeOf(rd))
	}
}

// assertStoredState reads the surface's status after the duplicate and
// asserts the first request's user survived (the duplicate payload did
// not re-apply). Payment has no reader; its row skips this check.
func assertStoredState(t *testing.T, sess *session, surface, wantUser string) {
	t.Helper()
	env, ok := statusRequest(surface, "m-check")
	if !ok {
		return
	}
	if got := stateUser(t, surface, sess.call(t, env)); got != wantUser {
		t.Fatalf("the duplicate must not re-apply: the user is %q, want %q", got, wantUser)
	}
}

// assertNoReplayEvents asserts the session's LAST call produced no
// events. Only replay sessions count events (a live session's events
// are interleaved broadcast frames that exchange skips on the wire),
// so this guards the duplicate replay cells: a duplicate must emit
// nothing (the step-5 pin, preserved here when duplicate_id_test.go
// is deleted).
func assertNoReplayEvents(t *testing.T, sess *session) {
	t.Helper()
	if !sess.replay {
		return
	}
	if sess.lastEvents != 0 {
		t.Fatalf("the duplicate must emit no events, got %d", sess.lastEvents)
	}
}

// runShape runs one matrix cell. Every shape's comment names its
// setup, its request and its expected response.
func runShape(t *testing.T, sess *session, surface, shape string) {
	t.Helper()
	switch shape {
	case "fresh":
		// setup: empty store. request: the state-moving request,
		// id m-fresh, v1. expected: ok, the id echoed.
		resp := sess.call(t, stateRequest(surface, "m-fresh", "cashier-1", 50000, 1))
		rd := decodeResponseData(t, resp)
		if !rd.OK || resp.ID != "m-fresh" {
			t.Fatalf("fresh request must succeed with the id echoed, got ok=%t id=%q code=%q", rd.OK, resp.ID, errCodeOf(rd))
		}
	case "duplicate":
		// setup: the first request stored under m-dup. request: the
		// SAME payload, same id, twice total. expected: the stored
		// response re-sent verbatim (same bytes, same seq and ts on
		// the live paths), no events from the duplicate (replay
		// cells; the step-5 pin), the state holding the first user.
		// The dispenser replay cell advances the manual clock before
		// the duplicate: the verbatim re-send must keep the ORIGINAL
		// ts, so the byte comparison pins ts too (a re-stamp
		// regression fails exactly this cell).
		first := sess.call(t, stateRequest(surface, "m-dup", "cashier-1", 50000, 1))
		if surface == "dispenser" && sess.replay && sess.advance != nil {
			sess.advance()
		}
		second := sess.call(t, stateRequest(surface, "m-dup", "cashier-1", 50000, 1))
		assertVerbatim(t, first, second)
		assertNoReplayEvents(t, sess)
		assertStoredState(t, sess, surface, "cashier-1")
	case "duplicate_different_payload":
		// setup: the first request stored under m-alt (user
		// cashier-1, 50000). request: the same id, different
		// payload (user cashier-2, 99000). expected: the stored
		// response wins verbatim; no events from the duplicate
		// (replay cells); the payload is NOT re-applied (the user
		// stays cashier-1).
		first := sess.call(t, stateRequest(surface, "m-alt", "cashier-1", 50000, 1))
		second := sess.call(t, stateRequest(surface, "m-alt", "cashier-2", 99000, 1))
		assertVerbatim(t, first, second)
		assertNoReplayEvents(t, sess)
		assertStoredState(t, sess, surface, "cashier-1")
	case "wrong_version":
		// setup: empty store. request: the state-moving request at
		// v=2, id m-v2. expected: unsupported_version with the
		// request's id; nothing stored, nothing applied.
		resp := sess.call(t, stateRequest(surface, "m-v2", "cashier-1", 50000, 2))
		assertCode(t, resp, "m-v2", "unsupported_version")
	case "wrong_version_stored_id":
		// setup: m-v2s stored by a v1 request. request: the same id
		// at v=2. expected: unsupported_version (the version gate
		// runs BEFORE the idempotency lookup), never the stored
		// response.
		first := sess.call(t, stateRequest(surface, "m-v2s", "cashier-1", 50000, 1))
		if rd := decodeResponseData(t, first); !rd.OK {
			t.Fatalf("setup request failed: %s", errCodeOf(rd))
		}
		resp := sess.call(t, stateRequest(surface, "m-v2s", "cashier-1", 50000, 2))
		assertCode(t, resp, "m-v2s", "unsupported_version")
	case "unknown_type":
		// setup: empty store. request: request.does_not_exist, id
		// m-unk, twice. expected: unknown_type with the id echoed,
		// then the stored unknown_type response re-sent verbatim
		// (the unknown-type duplicate fill-in row).
		unknown := reqEnv("m-unk", "request.does_not_exist", 1, map[string]string{"fuelling_point": "FP1"})
		first := sess.call(t, unknown)
		assertCode(t, first, "m-unk", "unknown_type")
		second := sess.call(t, unknown)
		assertVerbatim(t, first, second)
	default:
		t.Fatalf("unknown shape %q", shape)
	}
}

// TestDuplicateIdConformanceMatrix: 3 surfaces x 6 request shapes x
// {live, replay}; the consolidation of the wave's per-step RED tests
// plus the fill-in cells (unknown type duplicate, replay of V != 1,
// the already-canonical controller rows).
func TestDuplicateIdConformanceMatrix(t *testing.T) {
	for _, surface := range []string{"controller", "dispenser", "payment"} {
		for _, path := range []string{"live", "replay"} {
			for _, shape := range []string{
				"fresh", "duplicate", "duplicate_different_payload",
				"wrong_version", "wrong_version_stored_id", "unknown_type",
			} {
				surface, path, shape := surface, path, shape
				t.Run(surface+"/"+path+"/"+shape, func(t *testing.T) {
					st, stop := bootManual(t, app.Options{})
					defer stop()
					sess := openSession(t, st, surface, path)
					if sess.done != nil {
						defer sess.done()
					}
					runShape(t, sess, surface, shape)
				})
			}
		}
	}
}
