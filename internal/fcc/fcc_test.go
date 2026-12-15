// SPDX-License-Identifier: Apache-2.0
// Package fcc is the controller service: dispatch, per-connection
// idempotency, event fan-out to subscribers and the fcc_mute fault.
package fcc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
	"github.com/sulthonzh/forecourt-sim/internal/fp"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

func epoch() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

func doc() contract.StationDocument {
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

func newService(t *testing.T) *Service {
	t.Helper()
	st, err := core.Load(doc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(epoch(), 2027)
	var machines []*fp.Machine
	for _, f := range doc().FuellingPoints {
		machines = append(machines, fp.New(f.ID, f.Nozzles[0].ID, st, clk, fp.Jitter(clk.Rng())))
	}
	return NewService(st, clk, machines)
}

func reqEnv(id, reqType string, data any) contract.Envelope {
	raw, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	if string(raw) == "null" {
		raw = nil
	}
	return contract.Envelope{V: 1, Type: reqType, ID: id, Ts: "2027-01-01T00:00:01.500Z", Data: raw}
}

func decodeResponse(t *testing.T, env contract.Envelope) contract.ResponseData {
	t.Helper()
	var rd contract.ResponseData
	if err := json.Unmarshal(env.Data, &rd); err != nil {
		t.Fatalf("response data: %v", err)
	}
	return rd
}

func errCode(rd contract.ResponseData) string {
	if rd.Error == nil {
		return ""
	}
	return rd.Error.Code
}

func TestTenRequestTypesAnswerOK(t *testing.T) {
	svc := newService(t)
	mem := server.NewConnMemory()

	station := call(t, svc, mem, reqEnv("r1", "request.get_station", nil))
	rd := decodeResponse(t, station)
	if !rd.OK {
		t.Fatalf("get_station: %s", errCode(rd))
	}
	var sd contract.StationDocument
	if err := json.Unmarshal(rd.Result, &sd); err != nil || len(sd.FuellingPoints) != 4 {
		t.Fatalf("station result: %v", err)
	}

	fpResp := call(t, svc, mem, reqEnv("r2", "request.get_fp", contract.FpRef{FuellingPoint: "FP1"}))
	if rd = decodeResponse(t, fpResp); !rd.OK {
		t.Fatalf("get_fp: %s", errCode(rd))
	}
	var fs contract.FpStatus
	if err := json.Unmarshal(rd.Result, &fs); err != nil || fs.State != "IDLE" {
		t.Fatalf("fp status: %v %+v", err, fs)
	}

	auth := call(t, svc, mem, reqEnv("r3", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}))
	if rd = decodeResponse(t, auth); !rd.OK {
		t.Fatalf("authorise: %s", errCode(rd))
	}

	preset := call(t, svc, mem, reqEnv("r4", "request.preset", contract.PresetData{
		FuellingPoint: "FP1", Preset: &contract.Preset{Kind: "amount", AmountMinor: amountPtr(50000)},
	}))
	if rd = decodeResponse(t, preset); !rd.OK {
		t.Fatalf("preset: %s", errCode(rd))
	}

	// a preset without a preset answers bad_request
	bad := call(t, svc, mem, reqEnv("r4b", "request.preset", contract.PresetData{FuellingPoint: "FP1"}))
	if rd = decodeResponse(t, bad); rd.OK || errCode(rd) != "bad_request" {
		t.Fatalf("preset without a preset: %+v", rd)
	}

	for i, r := range []struct {
		id, tp string
		data   any
	}{
		{"r5", "request.stop", contract.FpRef{FuellingPoint: "FP1"}},
		{"r6", "request.lock", contract.FpRef{FuellingPoint: "FP1"}},
		{"r7", "request.unlock", contract.FpRef{FuellingPoint: "FP1"}},
		{"r8", "request.clear", contract.FpRef{FuellingPoint: "FP1"}},
	} {
		if rd = decodeResponse(t, call(t, svc, mem, reqEnv(r.id, r.tp, r.data))); !rd.OK {
			t.Fatalf("%s: %s", r.tp, errCode(rd))
		}
		_ = i
	}

	price := call(t, svc, mem, reqEnv("r9", "request.set_price", contract.PriceData{ProductID: "GAS95", UnitPriceMinor: 10500}))
	if rd = decodeResponse(t, price); !rd.OK {
		t.Fatalf("set_price: %s", errCode(rd))
	}

	tot := call(t, svc, mem, reqEnv("r10", "request.get_totals", contract.TotalsQuery{Nozzle: "FP1.1"}))
	if rd = decodeResponse(t, tot); !rd.OK {
		t.Fatalf("get_totals: %s", errCode(rd))
	}
	var tr contract.TotalsResult
	if err := json.Unmarshal(rd.Result, &tr); err != nil || tr.VolumeTotalML != 0 {
		t.Fatalf("totals: %v %+v", err, tr)
	}
}

func TestUnsupportedVersion(t *testing.T) {
	svc := newService(t)
	mem := server.NewConnMemory()
	env := reqEnv("r1", "request.get_station", nil)
	env.V = 2
	resp := call(t, svc, mem, env)
	rd := decodeResponse(t, resp)
	if rd.OK || errCode(rd) != "unsupported_version" {
		t.Fatalf("want unsupported_version, got %+v", rd)
	}
}

func TestControlTypeIsUnknownOnTheDevicePort(t *testing.T) {
	svc := newService(t)
	mem := server.NewConnMemory()
	resp := call(t, svc, mem, reqEnv("r1", "request.configure_clock", map[string]any{"advance_ms": 1}))
	rd := decodeResponse(t, resp)
	if rd.OK || errCode(rd) != "unknown_type" {
		t.Fatalf("want unknown_type, got %+v", rd)
	}
}

func TestMalformedDataIsBadRequest(t *testing.T) {
	svc := newService(t)
	mem := server.NewConnMemory()
	resp := call(t, svc, mem, contract.Envelope{
		V: 1, Type: "request.get_fp", ID: "r1", Ts: "2027-01-01T00:00:01.500Z",
		Data: json.RawMessage(`{"nope":true}`),
	})
	rd := decodeResponse(t, resp)
	if rd.OK || errCode(rd) != "bad_request" {
		t.Fatalf("want bad_request, got %+v", rd)
	}
}

func TestDuplicateIdResendsVerbatim(t *testing.T) {
	svc := newService(t)
	mem := server.NewConnMemory()
	first := call(t, svc, mem, reqEnv("r1", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}))
	// the same id, now with a different payload: it must NOT re-apply
	second := call(t, svc, mem, reqEnv("r1", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-2",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(20000)},
	}))
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytesEqual(b1, b2) {
		t.Fatalf("duplicate id must re-send the stored response verbatim:\n%s\n%s", b1, b2)
	}
	// one state transition only: the user of the first request survived
	fpResp := call(t, svc, mem, reqEnv("r2", "request.get_fp", contract.FpRef{FuellingPoint: "FP1"}))
	rd := decodeResponse(t, fpResp)
	var fs contract.FpStatus
	if err := json.Unmarshal(rd.Result, &fs); err != nil {
		t.Fatal(err)
	}
	if fs.UserID != "cashier-1" {
		t.Fatalf("the duplicate must not re-apply: user is %s", fs.UserID)
	}
}

func TestSecondConnectionHasItsOwnMemory(t *testing.T) {
	svc := newService(t)
	memA := server.NewConnMemory()
	memB := server.NewConnMemory()
	a := call(t, svc, memA, reqEnv("r1", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}))
	b := call(t, svc, memB, reqEnv("r1", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}))
	ba, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if bytesEqual(ba, bb) {
		t.Fatal("the second connection must produce its own response, not the stored one")
	}
}

func TestEventBroadcastReachesTwoSubscribersInOrder(t *testing.T) {
	svc := newService(t)
	l, err := svc.Serve("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	dial := func() net.Conn {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a, b := dial(), dial()
	defer a.Close()
	defer b.Close()
	// a dial returns before the server's Accept registers the sink:
	// wait until both subscribers are registered
	deadline := time.Now().Add(3 * time.Second)
	for svc.SubscriberCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("subscribers did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}
	mem := server.NewConnMemory()
	call(t, svc, mem, reqEnv("r1", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}))
	call(t, svc, mem, reqEnv("r2", "request.set_price", contract.PriceData{ProductID: "GAS95", UnitPriceMinor: 10500}))
	readTypes := func(c net.Conn, n int) []string {
		var out []string
		r := bufio.NewReader(c)
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		for len(out) < n {
			env, err := server.ReadFrame(r)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			out = append(out, env.Type)
		}
		return out
	}
	ta := readTypes(a, 2)
	tb := readTypes(b, 2)
	if len(ta) != 2 || ta[0] != "event.fp_state" || ta[1] != "event.price_changed" {
		t.Fatalf("subscriber a order: %v", ta)
	}
	for i := range ta {
		if ta[i] != tb[i] {
			t.Fatalf("subscribers disagree: %v vs %v", ta, tb)
		}
	}
}

func TestMuteQueuesAndFlushes(t *testing.T) {
	svc := newService(t)
	l, err := svc.Serve("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	for svc.SubscriberCount() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the subscriber did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}
	svc.SetMute(true)
	_ = server.WriteFrame(conn, reqEnv("r1", "request.get_station", nil))
	_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	r := bufio.NewReader(conn)
	if _, err := server.ReadFrame(r); err == nil {
		t.Fatal("a muted listener must not answer within the deadline")
	} else if !isTimeout(err) {
		t.Fatalf("want a timeout, got %v", err)
	}
	svc.SetMute(false)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	env, err := server.ReadFrame(r)
	if err != nil {
		t.Fatalf("queued frames must flush on unmute: %v", err)
	}
	if env.Type != "response" {
		t.Fatalf("want the queued response, got %s", env.Type)
	}
	// the next request answers live
	_ = server.WriteFrame(conn, reqEnv("r2", "request.get_station", nil))
	if _, err := server.ReadFrame(r); err != nil {
		t.Fatalf("after unmute a request must answer: %v", err)
	}
}

func volumePtr(v contract.VolumeML) *contract.VolumeML { return &v }

// TestMuteQueueDepthFollowsMuteAndFlush: while muted the responses
// queue, the depth tracks the deepest subscriber queue, and the
// flush on unmute empties it.
func TestMuteQueueDepthFollowsMuteAndFlush(t *testing.T) {
	svc := newService(t)
	l, err := svc.ServeObserved("127.0.0.1:0", server.Observer{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	for svc.SubscriberCount() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the subscriber did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := svc.MuteQueueDepth(); got != 0 {
		t.Fatalf("the queue must start empty, got %d", got)
	}
	svc.SetMute(true)
	for i := 0; i < 3; i++ {
		_ = server.WriteFrame(conn, reqEnv("q"+strconv.Itoa(i), "request.get_station", nil))
	}
	for svc.MuteQueueDepth() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("the queued responses must reach the depth, got %d", svc.MuteQueueDepth())
		}
		time.Sleep(2 * time.Millisecond)
	}
	svc.SetMute(false)
	if got := svc.MuteQueueDepth(); got != 0 {
		t.Fatalf("the flush must empty the queue, got %d", got)
	}
	_ = conn.SetReadDeadline(deadline)
	r := bufio.NewReader(conn)
	for i := 0; i < 3; i++ {
		env, err := server.ReadFrame(r)
		if err != nil {
			t.Fatalf("flushed frame %d: %v", i, err)
		}
		if env.Type != "response" {
			t.Fatalf("flushed frame %d must be the queued response, got %s", i, env.Type)
		}
	}
}

func amountPtr(a contract.MinorUnits) *contract.MinorUnits { return &a }

func call(t *testing.T, svc *Service, mem *server.ConnMemory, env contract.Envelope) contract.Envelope {
	t.Helper()
	resp, err := svc.Handle(nil, env, mem)
	if err != nil {
		t.Fatalf("handle %s: %v", env.Type, err)
	}
	if resp == nil {
		t.Fatalf("handle %s returned no response", env.Type)
	}
	return *resp
}

func bytesEqual(a, b []byte) bool { return bytes.Equal(a, b) }

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// TestNozzleOpsAnswerOnControllerWire: the controller request table
// answers nozzle_up and nozzle_down like the dispenser surface does
// (wave 2a): both accept through the shared void-op path, and an
// unknown fuelling point still answers bad_request.
func TestNozzleOpsAnswerOnControllerWire(t *testing.T) {
	svc := newService(t)
	mem := server.NewConnMemory()

	resp := call(t, svc, mem, reqEnv("n1", "request.nozzle_up", map[string]string{"fuelling_point": "FP1"}))
	res := decodeResponse(t, resp)
	if !res.OK {
		t.Fatalf("nozzle_up must be accepted, got ok=%t err=%+v", res.OK, res.Error)
	}
	var up contract.AcceptedResult
	if err := json.Unmarshal(res.Result, &up); err != nil {
		t.Fatalf("decode nozzle_up result: %v", err)
	}
	if !up.Accepted {
		t.Fatalf("want accepted true, got %+v", up)
	}

	resp = call(t, svc, mem, reqEnv("n2", "request.nozzle_down", map[string]string{"fuelling_point": "FP1"}))
	res = decodeResponse(t, resp)
	if !res.OK {
		t.Fatalf("nozzle_down must be accepted, got ok=%t err=%+v", res.OK, res.Error)
	}

	resp = call(t, svc, mem, reqEnv("n3", "request.nozzle_up", map[string]string{"fuelling_point": "FP9"}))
	res = decodeResponse(t, resp)
	if res.OK || res.Error == nil || res.Error.Code != "bad_request" {
		t.Fatalf("nozzle_up on an unknown fuelling point must answer bad_request, got ok=%t err=%+v", res.OK, res.Error)
	}
}

// TestMuteQueueOverflowCountsDrops: past the mute queue cap the
// oldest frame drops and the drop reaches the OnMuteDrop hook at
// both drop sites (OBS-7, #88).
func TestMuteQueueOverflowCountsDrops(t *testing.T) {
	svc := newService(t)
	drops := 0
	svc.SetHooks(Hooks{OnMuteDrop: func() { drops++ }})
	l, err := svc.ServeObserved("127.0.0.1:0", server.Observer{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	for svc.SubscriberCount() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the subscriber did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}
	svc.SetMute(true)

	// site 1: the event fan-out (emitToSinks)
	env := contract.Envelope{V: 1, Type: "event.ping"}
	for i := 0; i < muteQueueCap+3; i++ {
		svc.emitToSinks(env)
	}
	if drops != 3 {
		t.Fatalf("the fan-out must count one drop per frame past the cap, got %d", drops)
	}

	// site 2: the response queue (queueFor)
	svc.mu.Lock()
	var sink *tcpSink
	for _, sk := range svc.sinks {
		sink = sk
	}
	svc.mu.Unlock()
	if sink == nil {
		t.Fatal("no subscriber sink registered")
	}
	base := drops
	for i := 0; i < muteQueueCap+2; i++ {
		svc.queueFor(sink.conn, env)
	}
	if got := drops - base; got != muteQueueCap+2 {
		t.Fatalf("the response queue must count one drop per frame past the cap, got %d (want %d)", got, muteQueueCap+2)
	}
}
