package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/recording"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

func negBoot(t *testing.T, record string) (*app.Station, func()) {
	t.Helper()
	dir := t.TempDir()
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, DataDir: dir, Record: record,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0",
		},
	}
	st, err := app.Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return st, func() {
		cancel()
		<-done
	}
}

func setFault(t *testing.T, st *app.Station, kind string, on bool) {
	t.Helper()
	r := st.ControlRouter()
	if status, _ := r.Post("/faults", marshalFault(t, contract.Fault{Type: kind, On: on})); status != 200 {
		t.Fatalf("fault %s: status %d", kind, status)
	}
}

func marshalFault(t *testing.T, f contract.Fault) []byte {
	t.Helper()
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestFccMuteStopsAnsweringMidSale: the mute queues every frame, the
// sale still completes internally, and everything flushes in order on
// unmute.
func TestFccMuteStopsAnsweringMidSale(t *testing.T) {
	st, stop := negBoot(t, "")
	defer stop()
	pos := dialSub(t, st, st.Addresses()["fcc"])

	auth := contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}
	resp := pos.request("m1", "request.authorise", auth)
	var rd contract.ResponseData
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("authorise: %+v", rd.Error)
	}
	pos.drain()
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	pos.drain()

	setFault(t, st, "fcc_mute", true)
	_ = pos.conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if err := server.WriteFrame(pos.conn, mustEnv(t, "m2", "request.get_fp", contract.FpRef{FuellingPoint: "FP1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ReadFrame(bufio.NewReader(pos.r)); err == nil {
		t.Fatal("a muted listener must not answer within the deadline")
	} else if !isTimeout(err) {
		t.Fatalf("want a timeout, got %v", err)
	}

	// the sale still completes internally while muted
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	setFault(t, st, "fcc_mute", false)

	// the queued frames flush in order: the muted get_fp response, the
	// progress widgets, then the transaction the mute swallowed
	var txn contract.Transaction
	found := false
	_ = pos.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 200 && !found; i++ {
		env, err := server.ReadFrame(pos.r)
		if err != nil {
			break
		}
		if env.Type == "event.transaction" {
			if err := json.Unmarshal(env.Data, &txn); err != nil {
				t.Fatal(err)
			}
			found = true
		}
	}
	if !found || txn.VolumeML != 10000 || txn.AmountMinor != 100000 {
		t.Fatalf("the muted transaction must arrive after unmute: %+v (found %t)", txn, found)
	}
	pos.drain()
	// a fresh request answers live
	resp = pos.request("m3", "request.get_fp", contract.FpRef{FuellingPoint: "FP1"})
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("get_fp after unmute: %+v", rd.Error)
	}
	var fs contract.FpStatus
	if err := json.Unmarshal(rd.Result, &fs); err != nil {
		t.Fatal(err)
	}
	// the nozzle was never lowered: row 13 closes to NOZZLE
	if fs.State != "NOZZLE" || !fs.TransactionPending || fs.DeliveredML != 10000 {
		t.Fatalf("get_fp after the muted sale: %+v", fs)
	}
	pos.conn.Close()
}

func mustEnv(t *testing.T, id, reqType string, data any) contract.Envelope {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return contract.Envelope{V: 1, Type: reqType, ID: id, Ts: "2027-01-01T00:00:00.000Z", Data: raw}
}

func isTimeout(err error) bool {
	type timeout interface{ Timeout() bool }
	te, ok := err.(timeout)
	return ok && te.Timeout()
}

// TestPaymentTimeoutUnknownOutcome: no card inside the timeout window
// resolves unknown, and a reversal then resolves reversed.
func TestPaymentTimeoutUnknownOutcome(t *testing.T) {
	st, stop := negBoot(t, "")
	defer stop()
	pay := dial(t, st.Addresses()["payment"])
	resp := pay.request("p1", "request.sale", contract.SaleData{
		Reference: "pay-9", AmountMinor: 100000, Currency: "IDR", Method: "card",
	})
	var rd contract.ResponseData
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("sale: %+v", rd.Error)
	}
	advance := int64(35000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	var pr contract.PaymentResultData
	decodeData(t, pay.readEvent("event.payment_result"), &pr)
	if pr.Outcome != "timeout_unknown" {
		t.Fatalf("want timeout_unknown, got %+v", pr)
	}
	resp = pay.request("p2", "request.status", contract.ReferenceQuery{Reference: "pay-9"})
	decodeData(t, resp, &rd)
	var sr contract.StatusResult
	if err := json.Unmarshal(rd.Result, &sr); err != nil {
		t.Fatal(err)
	}
	if sr.State != "unknown" {
		t.Fatalf("status: %+v", sr)
	}
	resp = pay.request("p3", "request.reversal", contract.ReferenceQuery{Reference: "pay-9"})
	decodeData(t, resp, &rd)
	var rr contract.ReversalResultData
	if err := json.Unmarshal(rd.Result, &rr); err != nil {
		t.Fatal(err)
	}
	if rr.Outcome != "reversed" {
		t.Fatalf("reversal: %+v", rr)
	}
	var rev contract.ReversalResultData
	decodeData(t, pay.readEvent("event.reversal_result"), &rev)
	if rev.Outcome != "reversed" {
		t.Fatalf("reversal event: %+v", rev)
	}
	pay.conn.Close()
}

// TestStaleTankGauge: a frozen gauge reads high, so the variance is
// exactly the second sale's volume and the reading is stale.
func TestStaleTankGauge(t *testing.T) {
	st, stop := negBoot(t, "")
	defer stop()

	runSale := func(presetML contract.VolumeML) {
		control(t, st, "POST", "/actions", contract.Action{Type: "authorise", FuellingPoint: "FP1",
			Nozzle: "FP1.1", UserID: "cashier-1",
			Preset: &contract.Preset{Kind: "volume", VolumeML: &presetML}})
		control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
		advance := int64(20000)
		control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
		control(t, st, "POST", "/actions", contract.Action{Type: "clear", FuellingPoint: "FP1"})
	}
	runSale(10000)
	advance := int64(5000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance}) // a fresh gauge sample
	setFault(t, st, "gauge_stale", true)
	runSale(5000)
	advance = int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})

	body := control(t, st, "GET", "/oracle", nil)
	tanks := body["tanks"].([]any)
	var t1 map[string]any
	for _, row := range tanks {
		if row.(map[string]any)["tank_id"] == "T1" {
			t1 = row.(map[string]any)
		}
	}
	if t1 == nil {
		t.Fatal("no T1 row")
	}
	if t1["stale"] != true {
		t.Fatalf("the frozen gauge must be stale: %v", t1)
	}
	// gauge froze after the first sale; the second sale widened the gap
	if num(t, t1["variance_ml"]) != 5000 {
		t.Fatalf("want variance +5000 (the frozen gauge minus expected), got %v", t1["variance_ml"])
	}
}

// TestUnknownDispenserIdOnMultiDispenserStation: with more than one
// fuelling point an unknown id must answer not_found and leave every
// dispenser untouched; only a single-dispenser station may answer for
// any id.
func TestUnknownDispenserIdOnMultiDispenserStation(t *testing.T) {
	st, stop := negBoot(t, "")
	defer stop()
	disp := dial(t, st.Addresses()["dispenser"])

	// no nozzle named: on a multi-dispenser station this must not
	// silently authorise the first dispenser
	resp := disp.request("d9", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP9", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "none"},
	})
	var rd contract.ResponseData
	decodeData(t, resp, &rd)
	if rd.OK {
		t.Fatal("authorise FP9 on a 4-dispenser station must fail")
	}
	if rd.Error == nil || rd.Error.Code != "not_found" {
		t.Fatalf("want not_found, got %+v", rd.Error)
	}

	// the station state is unchanged: FP1 is still idle with no
	// authorisation and no pending transaction
	resp = disp.request("d10", "request.get_status", contract.DispenserRef{Dispenser: "FP1"})
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("get_status FP1: %+v", rd.Error)
	}
	var ds contract.DispenserStatus
	if err := json.Unmarshal(rd.Result, &ds); err != nil {
		t.Fatal(err)
	}
	if ds.State != "IDLE" || len(ds.Nozzles) != 1 || ds.Nozzles[0].TransactionPending || ds.Nozzles[0].Authorised {
		t.Fatalf("FP1 must be untouched: %+v", ds)
	}
	disp.conn.Close()
}

func posDrain(st *app.Station) {
	_ = st
}

// TestPrinterOfflineFault: while the fault is on the printer port
// refuses connections; clearing it accepts again.
func TestPrinterOfflineFault(t *testing.T) {
	st, stop := negBoot(t, "")
	defer stop()
	addr := st.Addresses()["printer"]
	setFault(t, st, "printer_offline", true)
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err != nil {
			break
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatal("printer_offline must refuse connections")
		}
		time.Sleep(20 * time.Millisecond)
	}
	setFault(t, st, "printer_offline", false)
	deadline = time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("clearing the fault must accept connections again")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestDuplicateAndReorderedEvents: a duplicate authorise causes one
// sale, the duplicate response is byte identical, and a shuffled
// transcript still replays clean.
func TestDuplicateAndReorderedEvents(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "transcript.ndjson")
	st, stop := negBoot(t, rec)
	defer stop()
	pos := dialSub(t, st, st.Addresses()["fcc"])

	auth := contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}
	first := pos.request("X", "request.authorise", auth)
	pos.drain()
	second := pos.request("X", "request.authorise", auth)
	b1, _ := json.Marshal(first)
	b2, _ := json.Marshal(second)
	if !bytes.Equal(b1, b2) {
		t.Fatal("the duplicate response must be byte identical")
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	control(t, st, "POST", "/actions", contract.Action{Type: "clear", FuellingPoint: "FP1"})
	pos.drain()
	pos.conn.Close()

	sales := 0
	for _, r := range st.Core().Ledger() {
		if r.Kind == "sale" {
			sales++
		}
	}
	if sales != 1 {
		t.Fatalf("the duplicate authorise caused %d sales, want 1", sales)
	}

	stop()

	raw, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 4 {
		t.Fatalf("transcript too short: %d", len(lines))
	}
	mid := lines[1 : len(lines)-1]
	for i := len(mid) - 1; i > 0; i-- {
		j := (i * 11) % (i + 1)
		mid[i], mid[j] = mid[j], mid[i]
	}
	shuffled := append([]string{lines[0]}, append(mid, lines[len(lines)-1])...)
	path := filepath.Join(dir, "shuffled.ndjson")
	if err := os.WriteFile(path, []byte(strings.Join(shuffled, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := recording.ReplayFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Mismatched != 0 {
		t.Fatalf("the shuffled transcript must replay clean: %+v", rep)
	}
}
