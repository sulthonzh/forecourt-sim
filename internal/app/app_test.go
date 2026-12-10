package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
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
		status, out = r.Get(path)
	} else {
		status, out = r.Post(path, raw)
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
	if status, _ := r.Post("/faults", marshal(t, contract.Fault{Type: "printer_offline", On: true})); status != 200 {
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
	if status, _ := r.Post("/faults", marshal(t, contract.Fault{Type: "printer_offline", On: false})); status != 200 {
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
		if status, out := r.Post("/clock", b); status != 200 {
			t.Fatalf("POST /clock: %d %v", status, out)
		}
	}
	cancel()
	<-done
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
