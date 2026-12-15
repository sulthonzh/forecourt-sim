// SPDX-License-Identifier: Apache-2.0
// Package e2e runs the golden sale end to end over real TCP sockets.
package e2e_test

import (
	"bufio"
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
	"github.com/sulthonzh/forecourt-sim/internal/jsonschema"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

func boot(t *testing.T) (*app.Station, func()) {
	t.Helper()
	dir := t.TempDir()
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, DataDir: dir,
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

type client struct {
	conn net.Conn
	r    *bufio.Reader
	t    *testing.T
}

func dial(t *testing.T, addr string) *client {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	return &client{conn: c, r: bufio.NewReader(c), t: t}
}

// dialSub waits until the connection is registered as a subscriber
// (a dial returns before the server's Accept loop registers the sink).
func dialSub(t *testing.T, st *app.Station, addr string) *client {
	t.Helper()
	c := dial(t, addr)
	deadline := time.Now().Add(3 * time.Second)
	for st.FCC().SubscriberCount() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the subscriber did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}
	return c
}

func (c *client) request(id, reqType string, data any) contract.Envelope {
	c.t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		c.t.Fatal(err)
	}
	env := contract.Envelope{V: 1, Type: reqType, ID: id, Ts: "2027-01-01T00:00:00.000Z", Data: raw}
	if err := server.WriteFrame(c.conn, env); err != nil {
		c.t.Fatal(err)
	}
	got, err := server.ReadFrame(c.r)
	if err != nil {
		c.t.Fatalf("%s: %v", reqType, err)
	}
	return got
}

// readEvent blocks for the next event of the wanted type.
func (c *client) readEvent(wantType string) contract.Envelope {
	c.t.Helper()
	for i := 0; i < 200; i++ {
		env, err := server.ReadFrame(c.r)
		if err != nil {
			c.t.Fatalf("read %s: %v", wantType, err)
		}
		if env.Type == wantType {
			return env
		}
	}
	c.t.Fatalf("no %s arrived", wantType)
	return contract.Envelope{}
}

func decodeData(t *testing.T, env contract.Envelope, into any) {
	t.Helper()
	if err := json.Unmarshal(env.Data, into); err != nil {
		t.Fatalf("%s data: %v", env.Type, err)
	}
}

func control(t *testing.T, st *app.Station, method, path string, body any) map[string]any {
	t.Helper()
	r := st.ControlRouter()
	raw, _ := json.Marshal(body)
	var status int
	var out any
	if method == "GET" {
		status, out = r.Get(path, "")
	} else {
		status, out = r.Post(path, raw, "")
	}
	if status != 200 {
		t.Fatalf("%s %s: status %d", method, path, status)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func num(t *testing.T, v any) int64 {
	t.Helper()
	f, ok := v.(float64)
	if !ok {
		t.Fatalf("not a number: %v", v)
	}
	return int64(f)
}

func TestGoldenSaleEndToEnd(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	addrs := st.Addresses()

	// 1. controller session
	pos := dialSub(t, st, addrs["fcc"])

	// 2. get_station
	resp := pos.request("r1", "request.get_station", map[string]any{})
	var rd contract.ResponseData
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("get_station: %+v", rd.Error)
	}
	var doc contract.StationDocument
	if err := json.Unmarshal(rd.Result, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.FuellingPoints) != 4 || len(doc.Tanks) != 3 || doc.Currency != "IDR" || doc.Products[0].UnitPriceMinor != 10000 {
		t.Fatalf("station doc: %+v", doc)
	}

	// 3. authorise FP1
	auth := contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}
	resp = pos.request("r2", "request.authorise", auth)
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("authorise: %+v", rd.Error)
	}
	var acc contract.AcceptedResult
	if err := json.Unmarshal(rd.Result, &acc); err != nil {
		t.Fatal(err)
	}
	if !acc.Accepted || acc.UnitPriceMinor != 10000 {
		t.Fatalf("accepted: %+v", acc)
	}
	var fs contract.FpStatus
	decodeData(t, pos.readEvent("event.fp_state"), &fs)
	if fs.State != "IDLE" || !fs.Authorised {
		t.Fatalf("fp_state after authorise: %+v", fs)
	}

	// 4. nozzle up through the control plane: FILLING at once (row 4a)
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	decodeData(t, pos.readEvent("event.fp_state"), &fs)
	if fs.State != "FILLING" {
		t.Fatalf("fp_state after nozzle up: %+v", fs)
	}

	// 4b. the dispenser port sees the same machine, delivered 0
	disp := dial(t, addrs["dispenser"])
	resp = disp.request("d1", "request.get_status", contract.DispenserRef{Dispenser: "FP1"})
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("dispenser get_status: %+v", rd.Error)
	}
	var ds contract.DispenserStatus
	if err := json.Unmarshal(rd.Result, &ds); err != nil {
		t.Fatal(err)
	}
	if ds.State != "FILLING" || ds.Nozzles[0].DeliveredML != 0 {
		t.Fatalf("dispenser status: %+v", ds)
	}

	// 4c. the sale completes when the clock advances
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	// drain the progress widgets until the transaction arrives
	var txn contract.Transaction
	for {
		env := pos.readEventAny()
		if env.Type == "event.transaction" {
			decodeData(t, env, &txn)
			break
		}
	}
	if txn.VolumeML != 10000 || txn.AmountMinor != 100000 || txn.UnitPriceMinor != 10000 ||
		txn.VolumeTotalML != 10000 || txn.TagLength != 0 {
		t.Fatalf("controller transaction: %+v", txn)
	}
	var dtxn contract.Transaction
	for {
		env := disp.readEventAny()
		if env.Type == "event.transaction" {
			decodeData(t, env, &dtxn)
			break
		}
	}
	if dtxn != txn {
		t.Fatalf("dispenser transaction differs:\n%+v\n%+v", dtxn, txn)
	}
	pos.drain()
	disp.drain()
	resp = pos.request("r3", "request.get_totals", contract.TotalsQuery{Nozzle: "FP1.1"})
	decodeData(t, resp, &rd)
	var tot contract.TotalsResult
	if err := json.Unmarshal(rd.Result, &tot); err != nil {
		t.Fatal(err)
	}
	if tot.VolumeTotalML != 10000 || tot.AmountTotalMinor != 100000 {
		t.Fatalf("totals: %+v", tot)
	}

	// 5. clear
	resp = pos.request("r4", "request.clear", contract.FpRef{FuellingPoint: "FP1"})
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("clear: %+v", rd.Error)
	}
	decodeData(t, pos.readEvent("event.fp_state"), &fs)
	if fs.State != "IDLE" {
		t.Fatalf("after clear: %+v", fs)
	}

	// 6. payment dialog
	pay := dial(t, addrs["payment"])
	sale := contract.SaleData{Reference: "pay-1", AmountMinor: 100000, Currency: "IDR", Method: "card"}
	resp = pay.request("p1", "request.sale", sale)
	decodeData(t, resp, &rd)
	var acc2 contract.SaleAccepted
	if err := json.Unmarshal(rd.Result, &acc2); err != nil {
		t.Fatal(err)
	}
	if !acc2.Accepted || acc2.ResultTimeoutMS != 30000 {
		t.Fatalf("sale: %+v", acc2)
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "card_inserted", Reference: "pay-1"})
	advance = int64(4000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	var pr contract.PaymentResultData
	decodeData(t, pay.readEvent("event.payment_result"), &pr)
	if pr.Outcome != "approved" {
		t.Fatalf("payment result: %+v", pr)
	}
	resp = pay.request("p2", "request.status", contract.ReferenceQuery{Reference: "pay-1"})
	decodeData(t, resp, &rd)
	var sr contract.StatusResult
	if err := json.Unmarshal(rd.Result, &sr); err != nil {
		t.Fatal(err)
	}
	if sr.State != "approved" {
		t.Fatalf("status: %+v", sr)
	}

	// 7. printer
	printerAddr := addrs["printer"]
	pc, err := net.Dial("tcp", printerAddr)
	if err != nil {
		t.Fatal(err)
	}
	job := append([]byte{0x1B, 0x40}, []byte("FORECOURT SIM\nAMOUNT 100000\nTHANK YOU\n")...)
	job = append(job, 0x1D, 0x56, 0x00)
	if _, err := pc.Write(job); err != nil {
		t.Fatal(err)
	}
	_ = pc.SetWriteDeadline(time.Now().Add(3 * time.Second))
	time.Sleep(200 * time.Millisecond)
	pc.Close()
	body := control(t, st, "GET", "/devices", nil)
	printerState := body["printer"].(map[string]any)
	if num(t, printerState["receipts"]) != 1 || num(t, printerState["cuts"]) != 1 {
		t.Fatalf("printer counters: %v", printerState)
	}
	textLog, err := os.ReadFile(filepath.Join(st.DataDir(), "receipt-1.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(textLog), "AMOUNT 100000") {
		t.Fatalf("text log: %q", textLog)
	}

	// 8. delivery, gauge sample, oracle
	control(t, st, "POST", "/actions", contract.Action{Type: "delivery", Tank: "T1", VolumeML: volumePtr(10000000)})
	advance = int64(5000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	body = control(t, st, "GET", "/oracle", nil)
	tanks := body["tanks"].([]any)
	t1 := tanks[0].(map[string]any)
	if t1["tank_id"] != "T1" || num(t, t1["opening_ml"]) != 20000000 ||
		num(t, t1["delivered_ml"]) != 10000000 || num(t, t1["sold_ml"]) != 10000 ||
		num(t, t1["expected_ml"]) != 29990000 || num(t, t1["gauge_ml"]) != 29990000 ||
		num(t, t1["variance_ml"]) != 0 || t1["stale"] != false {
		t.Fatalf("oracle T1: %v", t1)
	}

	// 9. snapshot, change, reset
	snap := control(t, st, "POST", "/snapshots", map[string]any{"name": "before-fp2"})
	id := snap["id"].(string)
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP2"})
	control(t, st, "POST", "/reset", contract.ResetInput{SnapshotID: id})
	pos.drain()
	resp = pos.request("r5", "request.get_fp", contract.FpRef{FuellingPoint: "FP2"})
	decodeData(t, resp, &rd)
	if err := json.Unmarshal(rd.Result, &fs); err != nil {
		t.Fatal(err)
	}
	if fs.State != "IDLE" {
		t.Fatalf("FP2 after reset: %+v", fs)
	}

	// 10. a control type on the controller port is unknown
	resp = pos.request("r6", "request.configure_clock", map[string]any{"advance_ms": 1})
	decodeData(t, resp, &rd)
	if rd.OK || rd.Error == nil || rd.Error.Code != "unknown_type" {
		t.Fatalf("configure_clock on the device port: %+v", rd)
	}
	pos.conn.Close()
	disp.conn.Close()
	pay.conn.Close()
}

// drain reads and drops frames until a short read deadline expires.
func (c *client) drain() {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		if _, err := server.ReadFrame(c.r); err != nil {
			break
		}
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
}

// readEventAny returns the next event envelope of any type.
func (c *client) readEventAny() contract.Envelope {
	c.t.Helper()
	for i := 0; i < 500; i++ {
		env, err := server.ReadFrame(c.r)
		if err != nil {
			c.t.Fatalf("read: %v", err)
		}
		if strings.HasPrefix(env.Type, "event.") {
			return env
		}
	}
	c.t.Fatal("no event arrived")
	return contract.Envelope{}
}

func volumePtr(v contract.VolumeML) *contract.VolumeML { return &v }

// loadContractSet loads every schema under contracts/v1.
func loadContractSet(t *testing.T) *jsonschema.Set {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
	dir = filepath.Join(dir, "contracts", "v1")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	set := jsonschema.NewSet()
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := set.Add(e.Name(), raw); err != nil {
			t.Fatalf("load %s: %v", e.Name(), err)
		}
	}
	return set
}

// TestAuthoriseWithoutUserIDTransactionValidates: the authorise schema
// does not require user_id, so the transaction it produces must still
// validate against transactionData.
func TestAuthoriseWithoutUserIDTransactionValidates(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	pos := dialSub(t, st, st.Addresses()["fcc"])

	resp := pos.request("u1", "request.authorise", contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	})
	var rd contract.ResponseData
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("authorise without user_id: %+v", rd.Error)
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	var txn contract.Transaction
	for {
		env := pos.readEventAny()
		if env.Type == "event.transaction" {
			decodeData(t, env, &txn)
			break
		}
	}
	if txn.UserID != "" || txn.VolumeML != 10000 {
		t.Fatalf("transaction without user_id: %+v", txn)
	}
	var doc any
	raw, err := json.Marshal(txn)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	errs := loadContractSet(t).ValidateAt("controller.json#/$defs/transactionData", doc)
	if len(errs) != 0 {
		t.Fatalf("transaction payload: %s", strings.Join(errs, "; "))
	}
	pos.conn.Close()
}
