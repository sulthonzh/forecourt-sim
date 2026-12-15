// SPDX-License-Identifier: Apache-2.0
package app_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

func bootManual(t *testing.T, opts app.Options) (*app.Station, func()) {
	t.Helper()
	opts.ClockMode = "manual"
	if opts.Speed == 0 {
		opts.Speed = 1.0
	}
	if opts.Seed == 0 {
		opts.Seed = 2027
	}
	if opts.Listen.FCC == "" {
		opts.Listen.FCC = "127.0.0.1:0"
	}
	if opts.Listen.Dispenser == "" {
		opts.Listen.Dispenser = "127.0.0.1:0"
	}
	if opts.Listen.Payment == "" {
		opts.Listen.Payment = "127.0.0.1:0"
	}
	if opts.Listen.Printer == "" {
		opts.Listen.Printer = "127.0.0.1:0"
	}
	if opts.Listen.Control == "" {
		opts.Listen.Control = "127.0.0.1:0"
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

func TestBootAddressesNonEmpty(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	addrs := st.Addresses()
	for _, name := range []string{"fcc", "dispenser", "payment", "printer", "control"} {
		a := addrs[name]
		if a == "" || !strings.HasPrefix(a, "127.0.0.1:") {
			t.Fatalf("%s listener: %q", name, a)
		}
		if _, port, err := net.SplitHostPort(a); err != nil || port == "0" {
			t.Fatalf("%s must report its bound port: %q", name, a)
		}
	}
}

func controlCall(t *testing.T, st *app.Station, method, path string, body any) map[string]any {
	t.Helper()
	r := st.ControlRouter()
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		raw = b
	}
	var status int
	var out any
	if method == "GET" {
		status, out = r.Get(path, "")
	} else {
		status, out = r.Post(path, raw, "")
	}
	if status != 200 {
		t.Fatalf("%s %s: status %d, body %v", method, path, status, out)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return m
}

func action(t *testing.T, st *app.Station, a contract.Action) {
	controlCall(t, st, "POST", "/actions", a)
}

func advance(t *testing.T, st *app.Station, ms int64) {
	controlCall(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &ms})
}

func TestSnapshotRestoreIsStateIdentical(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	snap := controlCall(t, st, "POST", "/snapshots", map[string]any{"name": "before"})
	id := snap["id"].(string)
	before := st.SnapshotState()

	action(t, st, contract.Action{Type: "authorise", FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)}})
	action(t, st, contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	advance(t, st, 20000)
	action(t, st, contract.Action{Type: "clear", FuellingPoint: "FP1"})

	if err := st.Restore(id); err != nil {
		t.Fatal(err)
	}
	after := st.SnapshotState()
	if !bytes.Equal(before, after) {
		t.Fatalf("restored state differs from the snapshot:\n%s\n%s", before, after)
	}
}

func TestMidSaleSnapshotRestoresTheSameSale(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	runTo := func() contract.Transaction {
		action(t, st, contract.Action{Type: "authorise", FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
			Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)}})
		action(t, st, contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
		advance(t, st, 5000)
		// snapshot mid-sale
		snap := controlCall(t, st, "POST", "/snapshots", map[string]any{"name": "midsale"})
		id := snap["id"].(string)
		advance(t, st, 15000)
		action(t, st, contract.Action{Type: "clear", FuellingPoint: "FP1"})
		txn := lastLedgerSale(st)
		if err := st.Restore(id); err != nil {
			t.Fatal(err)
		}
		return txn
	}
	first := runTo()
	second := runTo()
	if first.VolumeML != second.VolumeML || first.Ts != second.Ts || first.TransactionID != second.TransactionID {
		t.Fatalf("the restored run must replay the same transaction:\n%+v\n%+v", first, second)
	}
}

func lastLedgerSale(st *app.Station) contract.Transaction {
	ledger := st.Core().Ledger()
	var out contract.Transaction
	for _, rec := range ledger {
		if rec.Kind == "sale" {
			out = contract.Transaction{VolumeML: rec.VolumeML, Ts: rec.Ts}
		}
	}
	return out
}

func TestPrinterOfflineFaultClosesTheListener(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	addr := st.Addresses()["printer"]
	r := st.ControlRouter()
	if status, _ := r.Post("/faults", marshal(t, contract.Fault{Type: "printer_offline", On: true}), ""); status != 200 {
		t.Fatal("set fault failed")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err != nil {
			break // refused: the fault is live
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatal("printer_offline must refuse connections")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status, _ := r.Post("/faults", marshal(t, contract.Fault{Type: "printer_offline", On: false}), ""); status != 200 {
		t.Fatal("clear fault failed")
	}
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

func TestGoldenScenarioFiresInOrder(t *testing.T) {
	st, stop := bootManual(t, app.Options{Scenario: "golden"})
	defer stop()
	for i := 0; i < 30; i++ {
		advance(t, st, 1000)
	}
	ledger := st.Core().Ledger()
	var deliveries, sales int
	for _, rec := range ledger {
		switch rec.Kind {
		case "delivery":
			deliveries++
			if rec.Tank != "T1" || rec.VolumeML != 10000000 {
				t.Fatalf("delivery step: %+v", rec)
			}
			if rec.Ts != "2027-01-01T00:00:00.000Z" {
				t.Fatalf("the delivery fires at at_ms 0: %+v", rec)
			}
		case "sale":
			sales++
			if rec.VolumeML != 10000 {
				t.Fatalf("the golden sale is a 10000 mL preset: %+v", rec)
			}
		}
	}
	if deliveries != 1 || sales != 1 {
		t.Fatalf("want one delivery and one sale, got %d and %d", deliveries, sales)
	}
	m := st.FCC().Machine("FP1")
	if m.State() != "IDLE" || m.Status().TransactionPending {
		t.Fatalf("after clear the point is idle: %s pending %t", m.State(), m.Status().TransactionPending)
	}
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func volumePtr(v contract.VolumeML) *contract.VolumeML { return &v }

// TestSnapshotsRaceFreeAgainstControlActions hammers snapshot capture
// while control actions mutate the machines and the core. The serve
// goroutine captures the boot state the same way, so under -race this
// fails on any unsynchronized machine or core field.
func TestSnapshotsRaceFreeAgainstControlActions(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_ = st.ApplyAction(contract.Action{Type: "authorise", FuellingPoint: "FP1", UserID: "u1"})
			_ = st.ApplyAction(contract.Action{Type: "delivery", Tank: "T1", VolumeML: volumePtr(1)})
			_ = st.ApplyAction(contract.Action{Type: "stop", FuellingPoint: "FP1"})
		}
	}()
	for i := 0; i < 200; i++ {
		st.Snapshot("probe")
	}
	<-done
}

// TestSpeedUpdateIsRaceFreeAgainstTheWallDriver posts speed changes
// from the control router while the real-mode wall driver reads the
// speed every 10 ms; under -race this fails on an unsynchronized
// speed field.
func TestSpeedUpdateIsRaceFreeAgainstTheWallDriver(t *testing.T) {
	opts := app.Options{ClockMode: "real", Speed: 1.0, Seed: 2027}
	opts.Listen = app.Listen{
		FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
		Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
		Control: "127.0.0.1:0",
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
	r := st.ControlRouter()
	speeds := []float64{1.0, 2.5, 10, 0.5, 100, 3}
	for i := 0; i < 500; i++ {
		s := speeds[i%len(speeds)]
		b, err := json.Marshal(contract.ClockInput{Speed: &s})
		if err != nil {
			t.Fatal(err)
		}
		if status, out := r.Post("/clock", b, ""); status != 200 {
			t.Fatalf("POST /clock: %d %v", status, out)
		}
	}
	cancel()
	<-done
}

// TestClockAdvanceIsRejectedInRealClockMode pins the front-door
// collision gate: in real clock mode the wall driver owns the clock,
// so a control-plane advance must be answered with 400 bad_request
// instead of silently jumping the virtual time (the compose front
// door runs in real mode; an un-gated advance collides with a
// running scenario and completes fills mid-tutorial). Speed changes
// in real mode stay accepted; manual mode keeps advancing.
func TestClockAdvanceIsRejectedInRealClockMode(t *testing.T) {
	opts := app.Options{ClockMode: "real", Speed: 1.0, Seed: 2027}
	opts.Listen = app.Listen{
		FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
		Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
		Control: "127.0.0.1:0",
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
	defer func() {
		cancel()
		<-done
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r := st.ControlRouter()
	_, before := r.Get("/clock", "")
	ms := int64(20000)
	b, err := json.Marshal(contract.ClockInput{AdvanceMS: &ms})
	if err != nil {
		t.Fatal(err)
	}
	status, out := r.Post("/clock", b, "")
	if status != 400 {
		t.Fatalf("advance in real mode: want 400, got %d %v", status, out)
	}
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatal(err)
	}
	if e.Error.Code != "bad_request" {
		t.Fatalf("advance in real mode: want error code bad_request, got %q (%s)", e.Error.Code, body)
	}
	_, after := r.Get("/clock", "")
	nb := before.(contract.ClockState).Nanos
	na := after.(contract.ClockState).Nanos
	if na-nb >= 20*int64(time.Second) {
		t.Fatalf("the rejected advance must not move the clock: nanos before %d after %d", nb, na)
	}
}

// TestTankLowAlarmReachesTheWire drives a sale that drops a tank
// below 10 percent of capacity and expects one event.alarm with code
// tank_low on both the dispenser surface and the controller (fcc)
// surface. core queues the alarm; the engine tick drains it.
func TestTankLowAlarmReachesTheWire(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	var dispAlarms []contract.Envelope
	st.SetEngineCapture(func(surface string, env contract.Envelope) {
		if surface == "disp_out" && env.Type == "event.alarm" {
			dispAlarms = append(dispAlarms, env)
		}
	})
	var fccAlarms []contract.Envelope
	st.FCC().SetCapture(func(env contract.Envelope) {
		if env.Type == "event.alarm" {
			fccAlarms = append(fccAlarms, env)
		}
	})
	vol := contract.VolumeML(8000001)
	action(t, st, contract.Action{Type: "set_fill_mode", FuellingPoint: "FP1", Mode: "instant"})
	action(t, st, contract.Action{Type: "authorise", FuellingPoint: "FP4", Preset: &contract.Preset{Kind: "volume", VolumeML: &vol}})
	action(t, st, contract.Action{Type: "nozzle_up", FuellingPoint: "FP4"})
	advance(t, st, 200)
	if len(dispAlarms) != 1 {
		t.Fatalf("want one alarm on the dispenser surface, got %d", len(dispAlarms))
	}
	var data contract.AlarmData
	if err := json.Unmarshal(dispAlarms[0].Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Code != "tank_low" || data.Device != "T3" || data.Severity != "warning" {
		t.Fatalf("alarm data: %+v", data)
	}
	if len(fccAlarms) != 1 || fccAlarms[0].Type != "event.alarm" {
		t.Fatalf("want one alarm on the controller surface, got %+v", fccAlarms)
	}
	// the alarm does not repeat while the tank stays low
	vol2 := contract.VolumeML(1000)
	action(t, st, contract.Action{Type: "authorise", FuellingPoint: "FP4", Preset: &contract.Preset{Kind: "volume", VolumeML: &vol2}})
	action(t, st, contract.Action{Type: "nozzle_up", FuellingPoint: "FP4"})
	advance(t, st, 200)
	if len(dispAlarms) != 1 || len(fccAlarms) != 1 {
		t.Fatalf("tank_low must not repeat: disp %d fcc %d", len(dispAlarms), len(fccAlarms))
	}
}

// bootFSC boots a station with the fleet controller command line
// listener on an ephemeral loopback port.
func bootFSC(t *testing.T) (*app.Station, func()) {
	t.Helper()
	opts := app.Options{
		DataDir: t.TempDir(),
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0", FSC: "127.0.0.1:0",
		},
	}
	return bootManual(t, opts)
}

// TestFscListenerIsOptIn: an empty FSC address starts no command line
// listener, a set address joins the listener set and answers the
// remote password gate.
func TestFscListenerIsOptIn(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	if _, ok := st.Addresses()["fsc"]; ok {
		stop()
		t.Fatal("an empty fsc address must not start the listener")
	}
	stop()

	st, stop = bootFSC(t)
	defer stop()
	addr, ok := st.Addresses()["fsc"]
	if !ok {
		t.Fatal("the fsc listener must start with an address")
	}
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	greeting := make([]byte, 64)
	total := 0
	for total < len("Password: ") {
		n, err := conn.Read(greeting[total:])
		total += n
		if err != nil {
			t.Fatalf("greeting read: %v (got %q)", err, string(greeting[:total]))
		}
	}
	if !strings.Contains(string(greeting[:total]), "Password: ") {
		t.Fatalf("the ethernet session must open at the password gate, got %q", string(greeting[:total]))
	}
}

// fscTalk dials the fsc port, completes the ethernet login and runs
// one privileged command, returning the answer bytes.
func fscTalk(t *testing.T, addr, cmd string) string {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	read := func(suffix string) string {
		t.Helper()
		buf := make([]byte, 512)
		out := ""
		deadline := time.Now().Add(3 * time.Second)
		for !strings.HasSuffix(out, suffix) {
			if time.Now().After(deadline) {
				t.Fatalf("the answer never reached %q, got %q", suffix, out)
			}
			n, err := conn.Read(buf)
			out += string(buf[:n])
			if err != nil {
				break
			}
		}
		if !strings.HasSuffix(out, suffix) {
			t.Fatalf("the answer must end with %q, got %q", suffix, out)
		}
		return out
	}
	read("Password: ")
	for _, line := range []string{"hello", "HELLO", "hello"} {
		if _, err := conn.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	read("L>")
	if _, err := conn.Write([]byte(cmd + "\n")); err != nil {
		t.Fatal(err)
	}
	return read("L>")
}

// TestFscAuthoriseRoutesTheControlBody: SET PUMP ON through the fsc
// port runs the same authorise body the control plane action runs:
// the fuelling point machine lands authorised by the manager user.
func TestFscAuthoriseRoutesTheControlBody(t *testing.T) {
	st, stop := bootFSC(t)
	defer stop()
	out := fscTalk(t, st.Addresses()["fsc"], "SET PUMP ON 1")
	if !strings.Contains(out, "PUMP 1 ON") {
		t.Fatalf("SET PUMP ON must confirm, got %q", out)
	}
	status := st.Dispenser("FP1").Status().Nozzles[0]
	if !status.Authorised || status.UserID != "manager" {
		t.Fatalf("the fuelling point must be authorised by the manager user: %+v", status)
	}
}

// parseMetrics turns a Prometheus text body into a series map: the
// key is the rendered series name with its labels.
func parseMetrics(t *testing.T, body string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, line := range strings.Split(body, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.LastIndex(line, " ")
		if i < 0 {
			t.Fatalf("metrics line %q has no value", line)
		}
		v, err := strconv.ParseInt(line[i+1:], 10, 64)
		if err != nil {
			t.Fatalf("metrics line %q: %v", line, err)
		}
		out[line[:i]] = v
	}
	return out
}

// scrapeMetrics fetches /metrics over the real control listener.
func scrapeMetrics(t *testing.T, addr string) string {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET /metrics: status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("GET /metrics content type: %q", ct)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestMetricsEndpointSeries: the scrape over the control listener
// exposes every planned family, and the driven traffic lands in the
// series with the right labels and values.
func TestMetricsEndpointSeries(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	addrs := st.Addresses()

	// one controller exchange, one unknown type, one event broadcast
	// to the subscriber
	pos := dialSub(t, st, addrs["fcc"])
	sendFrame(t, pos, "r1", "request.get_station", map[string]any{})
	sendFrame(t, pos, "r2", "request.bogus", map[string]any{})
	var auth contract.AuthoriseData
	auth = contract.AuthoriseData{FuellingPoint: "FP1", Nozzle: "FP1.1"}
	sendFrame(t, pos, "r3", "request.authorise", auth)
	readFrames(t, pos, 4) // three responses plus the fp_state event

	// one dispenser exchange
	disp := dialDev(t, addrs["dispenser"])
	sendFrame(t, disp, "d1", "request.get_status", map[string]any{"dispenser": "FP1"})
	readFrames(t, disp, 1)

	// one payment exchange: the payment surface counters were
	// unpinned, so a mis-ordered increment there would have passed
	pay := dialDev(t, addrs["payment"])
	sendFrame(t, pay, "q1", "request.status", map[string]any{"reference": "pay-none"})
	readFrames(t, pay, 1)

	// one control request over the real HTTP listener
	resp, err := http.Get("http://" + addrs["control"] + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	body := scrapeMetrics(t, addrs["control"])
	for _, family := range []struct{ name, kind string }{
		{"forecourt_sim_messages_total", "counter"},
		{"forecourt_sim_unknown_commands_total", "counter"},
		{"forecourt_sim_oversized_dropped_total", "counter"},
		{"forecourt_sim_events_broadcast_total", "counter"},
		{"forecourt_sim_connections_shed_total", "counter"},
		{"forecourt_sim_write_timeouts_total", "counter"},
		{"forecourt_sim_control_requests_total", "counter"},
		{"forecourt_sim_device_connections", "gauge"},
		{"forecourt_sim_control_inflight", "gauge"},
		{"forecourt_sim_fcc_mute_queue_depth", "gauge"},
		{"forecourt_sim_fcc_muted", "gauge"},
		{"forecourt_sim_printer_unknown_commands", "gauge"},
	} {
		if !strings.Contains(body, "# TYPE "+family.name+" "+family.kind) {
			t.Fatalf("the scrape must expose %s as a %s:\n%s", family.name, family.kind, body)
		}
	}
	series := parseMetrics(t, body)
	want := map[string]int64{
		`forecourt_sim_messages_total{dir="in",surface="fcc"}`:                               3,
		`forecourt_sim_messages_total{dir="out",surface="fcc"}`:                              4,
		`forecourt_sim_messages_total{dir="in",surface="dispenser"}`:                         1,
		`forecourt_sim_messages_total{dir="out",surface="dispenser"}`:                        1,
		`forecourt_sim_messages_total{dir="in",surface="payment"}`:                           1,
		`forecourt_sim_messages_total{dir="out",surface="payment"}`:                          1,
		`forecourt_sim_unknown_commands_total{surface="fcc"}`:                                1,
		`forecourt_sim_events_broadcast_total{surface="fcc"}`:                                1,
		`forecourt_sim_control_requests_total{endpoint="healthz",method="GET",status="200"}`: 1,
		`forecourt_sim_device_connections{listener="fcc"}`:                                   1,
		`forecourt_sim_device_connections{listener="dispenser"}`:                             1,
		`forecourt_sim_device_connections{listener="payment"}`:                               1,
		`forecourt_sim_device_connections{listener="printer"}`:                               0,
		`forecourt_sim_device_connections{listener="fsc"}`:                                   0,
		`forecourt_sim_device_connections{listener="atg"}`:                                   0,
		"forecourt_sim_control_inflight":                                                     0,
		"forecourt_sim_fcc_mute_queue_depth":                                                 0,
		"forecourt_sim_fcc_muted":                                                            0,
		"forecourt_sim_printer_unknown_commands":                                             0,
	}
	for key, value := range want {
		if got, ok := series[key]; !ok || got != value {
			t.Fatalf("series %s: want %d, got %d (present %t)", key, value, got, ok)
		}
	}
	pos.Close()
	disp.Close()
	pay.Close()
}

// dialDev dials one NDJSON device port and reads its frames.
func dialDev(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// dialSub dials the controller port and waits for the subscriber to
// register.
func dialSub(t *testing.T, st *app.Station, addr string) net.Conn {
	t.Helper()
	c := dialDev(t, addr)
	deadline := time.Now().Add(3 * time.Second)
	for st.FCC().SubscriberCount() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the subscriber did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}
	return c
}

// sendFrame writes one request envelope.
func sendFrame(t *testing.T, c net.Conn, id, reqType string, data any) {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	env := contract.Envelope{V: 1, Type: reqType, ID: id, Ts: "2027-01-01T00:00:00.000Z", Data: raw}
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

// readFrames reads n response or event frames.
func readFrames(t *testing.T, c net.Conn, n int) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReader(c)
	for i := 0; i < n; i++ {
		line, err := r.ReadBytes('\n')
		if err != nil {
			t.Fatalf("frame %d of %d: %v", i+1, n, err)
		}
		if !json.Valid(line) {
			t.Fatalf("frame %d of %d is not JSON: %q", i+1, n, line)
		}
	}
}

// eventCapture is an io.Writer that decodes each oplog line and hands
// it to a channel (race-free capture for tests).
type eventCapture struct {
	ch chan map[string]any
}

func (e *eventCapture) Write(b []byte) (int, error) {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err == nil {
		select {
		case e.ch <- m:
		default:
		}
	}
	return len(b), nil
}

// TestOperationLogSeesListeningAndFault: the wired logger receives
// station_listening when the listeners start and fault_set when a
// fault changes, as JSON lines with level and fields.
func TestOperationLogSeesListeningAndFault(t *testing.T) {
	capture := &eventCapture{ch: make(chan map[string]any, 32)}
	logger := oplog.New(capture)
	st, stop := bootManual(t, app.Options{Log: logger})
	defer stop()

	controlCall(t, st, "POST", "/faults", contract.Fault{Type: "fcc_mute", On: true})

	next := func() map[string]any {
		t.Helper()
		select {
		case m := <-capture.ch:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("the operation log stayed silent")
			return nil
		}
	}
	listening := next()
	if listening["msg"] != "station_listening" || listening["level"] != "info" {
		t.Fatalf("the first event must be station_listening: %v", listening)
	}
	if _, ok := listening["listeners"]; !ok {
		t.Fatalf("station_listening must carry the listeners: %v", listening)
	}
	fault := next()
	if fault["msg"] != "fault_set" || fault["level"] != "info" {
		t.Fatalf("the second event must be fault_set: %v", fault)
	}
	if fault["fault"] != "fcc_mute" || fault["on"] != true {
		t.Fatalf("fault_set must carry the fault and its state: %v", fault)
	}
}

// TestControlRateLimitWiresTheLimiter: ControlRateLimit wires the
// token bucket into the station's router: unset leaves the plane
// unlimited, a positive value answers 429 with a whole-second
// Retry-After past the burst.
func TestControlRateLimitWiresTheLimiter(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	if st.ControlRouter().Limit != nil {
		t.Fatal("an unset ControlRateLimit must leave the control plane unlimited")
	}

	limited, stopLimited := bootManual(t, app.Options{ControlRateLimit: 1})
	defer stopLimited()
	r := limited.ControlRouter()
	req := httptest.NewRequest("GET", "/healthz", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("the first request must pass: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 429 {
		t.Fatalf("the second request on one connection must be limited: %d", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After must be whole seconds, got %q", got)
	}
}

// TestControlIndexBodyIsStable: GET / answers the endpoint index over
// the real control listener; the exact bytes are pinned, so any
// change to the index is deliberate.
func TestControlIndexBodyIsStable(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	resp, err := http.Get("http://" + st.Addresses()["control"] + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET / must answer 200, got %d", resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"endpoints":["/healthz","/station","/clock","/devices","/actions","/faults","/scenarios","/snapshots","/reset","/oracle","/recordings"]}` + "\n"
	if string(b) != want {
		t.Fatalf("the GET / index body must stay byte-stable:\nwant %q\ngot  %q", want, string(b))
	}
}
