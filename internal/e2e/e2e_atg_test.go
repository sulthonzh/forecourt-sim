// SPDX-License-Identifier: Apache-2.0
// The tank gauge end to end: the serial format over the ATG listener
// of a whole station, with a sale moving the tank volumes.
package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/atg"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// bootATG boots a station with the tank gauge listener on an
// ephemeral loopback port; the returned dir is the station data
// directory (receipts land there).
func bootATG(t *testing.T) (*app.Station, string, func()) {
	t.Helper()
	dir := t.TempDir()
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, DataDir: dir,
		ATGProfile: "tls2",
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0", ATG: "127.0.0.1:0",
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
	for len(st.Addresses()) < 6 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return st, dir, func() {
		cancel()
		<-done
	}
}

// atgExchange sends one request frame over the gauge socket and reads
// one response frame.
func atgExchange(t *testing.T, c net.Conn, request string) []byte {
	t.Helper()
	if _, err := c.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	resp, err := bufio.NewReader(c).ReadBytes(atg.ETX)
	if err != nil {
		t.Fatalf("read gauge response: %v", err)
	}
	return resp
}

// gaugeChecksum verifies the response checksum the way a host does:
// everything up to the checksum plus the checksum value adds to zero
// mod 65536.
func gaugeChecksum(t *testing.T, resp []byte) {
	t.Helper()
	body := resp[:len(resp)-1]
	sum := 0
	for _, b := range body[:len(body)-4] {
		sum += int(b)
	}
	cs := 0
	for _, r := range string(body[len(body)-4:]) {
		var d int
		switch {
		case r >= '0' && r <= '9':
			d = int(r - '0')
		case r >= 'A' && r <= 'F':
			d = int(r-'A') + 10
		default:
			t.Fatalf("bad checksum digit %q in %q", r, resp)
		}
		cs = cs*16 + d
	}
	if (sum+cs)%65536 != 0 {
		t.Fatalf("the response checksum must verify: %q", resp)
	}
}

// tankVolume reads the volume float of the first tank record of an
// i201TT computer format response: SOH, the code, the date, then TT,
// the product code, the status bits and the field count.
func tankVolume(t *testing.T, resp []byte) float64 {
	t.Helper()
	const off = 1 + len("i20101") + 10 + 2 + 1 + 4 + 2
	if len(resp) < off+8 {
		t.Fatalf("response too short for a tank record: %q", resp)
	}
	vol, err := atg.ParseFloat(string(resp[off : off+8]))
	if err != nil {
		t.Fatalf("volume field: %v", err)
	}
	return vol
}

func TestAtgGaugeEndToEnd(t *testing.T) {
	st, _, stop := bootATG(t)
	defer stop()
	addrs := st.Addresses()

	gauge := dial(t, addrs["atg"]).conn
	defer func() { _ = gauge.Close() }()

	// 1. inventory for all tanks: three tank records in one frame.
	resp := atgExchange(t, gauge, "\x01i20100\x03")
	if resp[0] != atg.SOH || resp[len(resp)-1] != atg.ETX {
		t.Fatalf("the response must be framed: %q", resp)
	}
	if !bytes.HasPrefix(resp, []byte{atg.SOH, 'i', '2', '0', '1', '0', '0'}) {
		t.Fatalf("the function code must be echoed: %q", resp)
	}
	gaugeChecksum(t, resp)
	// SOH + code + date + three 65 character tank records + tag +
	// checksum + ETX
	if len(resp) != 1+6+10+3*65+2+4+1 {
		t.Fatalf("want three tank records, got %d bytes: %q", len(resp), resp)
	}

	// 2. an unknown function gets the fixed error frame.
	resp = atgExchange(t, gauge, "\x01I99999\x03")
	if !bytes.Equal(resp, []byte{atg.SOH, '9', '9', '9', '9', 'F', 'F', '1', 'B', atg.ETX}) {
		t.Fatalf("want the 9999FF1B error frame, got %q", resp)
	}

	// 3. an upper case request asks for the display format: no tag.
	resp = atgExchange(t, gauge, "\x01I20100\x03")
	if bytes.Contains(resp, []byte("&&")) {
		t.Fatalf("the display format carries no checksum: %q", resp)
	}
	if !bytes.Contains(resp, []byte("INVENTORY REPORT")) {
		t.Fatalf("the display report carries its title: %q", resp)
	}

	// 4. one tank inventory before any sale: T1 at its opening stock.
	resp = atgExchange(t, gauge, "\x01i20101\x03")
	if vol := tankVolume(t, resp); vol != 20000000 {
		t.Fatalf("T1 opens at 20000000 mL, got %v", vol)
	}

	// 5. a sale through the controller port: authorise, nozzle up,
	// advance the clock until the transaction lands.
	pos := dialSub(t, st, addrs["fcc"])
	auth := contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "atg-e2e",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}
	r := pos.request("a1", "request.authorise", auth)
	var rd contract.ResponseData
	decodeData(t, r, &rd)
	if !rd.OK {
		t.Fatalf("authorise: %+v", rd.Error)
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	for {
		env := pos.readEventAny()
		if env.Type == "event.transaction" {
			break
		}
	}

	// 6. the gauge sees the stock drop: 20000000 minus 10000.
	resp = atgExchange(t, gauge, "\x01i20101\x03")
	if vol := tankVolume(t, resp); vol != 19990000 {
		t.Fatalf("after a 10000 mL sale the gauge reads 19990000 mL, got %v", vol)
	}
}

// TestAtgPortStaysOffTheControlPlane: the gauge listener is a device
// port. An HTTP request for a control plane path gets no answer from
// it, because the serial protocol has no such message.
func TestAtgPortStaysOffTheControlPlane(t *testing.T) {
	st, _, stop := bootATG(t)
	defer stop()
	c := dial(t, st.Addresses()["atg"]).conn
	defer func() { _ = c.Close() }()
	if _, err := c.Write([]byte("GET /clock HTTP/1.1\r\nHost: x\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	buf := make([]byte, 512)
	if n, err := c.Read(buf); err == nil {
		t.Fatalf("the gauge port must not answer control plane traffic, got %q", buf[:n])
	}
}

// TestAtgAlarmHistorySurvivesRestore: the gauge alarm history rides
// the snapshot, so a restore answers I11100 with the same records
// instead of re-deriving the alarm from the tank stock.
func TestAtgAlarmHistorySurvivesRestore(t *testing.T) {
	st, _, stop := bootATG(t)
	defer stop()
	addrs := st.Addresses()
	gauge := dial(t, addrs["atg"]).conn
	defer func() { _ = gauge.Close() }()
	lowSell := func(presetML contract.VolumeML) {
		// row 17: acknowledge the previous sale so the point is idle
		control(t, st, "POST", "/actions", contract.Action{Type: "clear", FuellingPoint: "FP4"})
		control(t, st, "POST", "/actions", contract.Action{Type: "authorise", FuellingPoint: "FP4",
			Nozzle: "FP4.1", UserID: "atg-e2e",
			Preset: &contract.Preset{Kind: "volume", VolumeML: &presetML}})
		control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP4"})
		advance := int64(200)
		control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	}

	// T3 (20000000 capacity, 2000000 threshold, 10000000 opening):
	// cross under, recover over, cross under again: the non priority
	// alarm history (I11200, the report the tank low warning lands
	// in) then holds occurrence, clear, occurrence, 20 bytes each
	control(t, st, "POST", "/actions", contract.Action{Type: "set_fill_mode", FuellingPoint: "FP4", Mode: "instant"})
	lowSell(8000001)
	_ = atgExchange(t, gauge, "\x01i11300\x03") // syncs the occurrence
	control(t, st, "POST", "/actions", contract.Action{Type: "delivery", Tank: "T3",
		VolumeML: volumePtr(1000000)})
	_ = atgExchange(t, gauge, "\x01i11300\x03") // syncs the clear
	lowSell(1000001)
	before := atgExchange(t, gauge, "\x01i11200\x03")
	if len(before) != 1+6+10+3*20+2+4+1 {
		t.Fatalf("the alarm history must carry three records (20 bytes each): %d bytes, %q", len(before), before)
	}

	// snapshot, then simulate a fresh process (S00100 cold start
	// wipes the gauge's alarm state, so the next scan re-derives the
	// alarm from stock), then restore: the original history must come
	// back out of the snapshot
	snap := control(t, st, "POST", "/snapshots", map[string]any{"name": "alarmed"})
	id := snap["id"].(string)
	_ = atgExchange(t, gauge, "\x01S00100\x03")
	if wiped := atgExchange(t, gauge, "\x01i11200\x03"); bytes.Equal(wiped, before) {
		t.Fatalf("the cold start must wipe the carried history, got %q", wiped)
	}
	advance := int64(5000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	control(t, st, "POST", "/reset", map[string]any{"snapshot_id": id})
	after := atgExchange(t, gauge, "\x01i11200\x03")
	if !bytes.Equal(before, after) {
		t.Fatalf("the alarm history must survive the restore:\nbefore %q\nafter  %q", before, after)
	}
}

// TestAtgListenerIgnoresGaugeStale: the gauge_stale fault freezes the
// oracle's sampled reading (the /oracle rows go stale); the gauge
// listener itself reads the live stock and never sees the fault,
// which is what docs/contract/control.md states.
func TestAtgListenerIgnoresGaugeStale(t *testing.T) {
	st, _, stop := bootATG(t)
	defer stop()

	gauge := dial(t, st.Addresses()["atg"]).conn
	defer func() { _ = gauge.Close() }()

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
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance}) // a fresh oracle sample
	setFault(t, st, "gauge_stale", true)
	runSale(5000)

	// the oracle reading is frozen (the negative suite pins that); the
	// listener must still report live stock: both sales left the tank
	resp := atgExchange(t, gauge, "\x01i20101\x03")
	if got := tankVolume(t, resp); got != 20000000-15000 {
		t.Fatalf("the gauge listener must read live stock (19985000 mL), got %v", got)
	}
}

// bootHLD boots a station with the tank gauge on the tls-hld profile
// and an armed serial security code, on ephemeral loopback ports.
func bootHLD(t *testing.T, security string) (*app.Station, func()) {
	t.Helper()
	dir := t.TempDir()
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, DataDir: dir,
		ATGProfile: "tls-hld", ATGSecurity: security,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0", ATG: "127.0.0.1:0",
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
	t.Cleanup(func() {
		cancel()
		<-done
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if a := st.Addresses()["atg"]; a != "" {
			return st, func() { cancel(); <-done }
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the atg listener never came up")
	return nil, nil
}

// TestAtgHLDEndToEnd: the tls-hld profile answers the inventory and
// status reports over TCP in the HLD text layout, and the armed
// serial security switch gates the wire: a request without the code
// is silent, the code change answers I50400 and re-keys the wire.
func TestAtgHLDEndToEnd(t *testing.T) {
	st, stop := bootHLD(t, "134428")
	defer stop()

	gauge := dial(t, st.Addresses()["atg"]).conn
	defer func() { _ = gauge.Close() }()

	// silence: the switch is armed and the request carries no code
	if resp := hldExchangeSilent(t, gauge, "\x01I20100\x03"); resp != nil {
		t.Fatalf("an unarmed request must be silent, got %q", resp)
	}

	// the inventory with the correct code
	resp := atgExchange(t, gauge, "\x01134428I20100\x03")
	want := []byte("\x01\r\nI20100\r\nTANK    HEIGHT    WATER    TEMP\r\n" +
		"  1      200.0      0.0     25.00\r\n" +
		"  2      180.0      0.0     25.00\r\n" +
		"  3      150.0      0.0     25.00\r\n\x03")
	if !bytes.Equal(resp, want) {
		t.Fatalf("HLD inventory:\n got %q\nwant %q", resp, want)
	}

	// the status report
	resp = atgExchange(t, gauge, "\x01134428I20500\x03")
	want = []byte("\x01\r\nI20500\r\nTANK    STATUS\r\n" +
		"  1     ALL FUNCTIONS NORMAL\r\n" +
		"  2     ALL FUNCTIONS NORMAL\r\n" +
		"  3     ALL FUNCTIONS NORMAL\r\n\x03")
	if !bytes.Equal(resp, want) {
		t.Fatalf("HLD status:\n got %q\nwant %q", resp, want)
	}

	// an unknown code answers the bare 9999 frame
	resp = atgExchange(t, gauge, "\x01134428I10100\x03")
	if !bytes.Equal(resp, []byte("\x019999\x03")) {
		t.Fatalf("unknown code:\n got %q\nwant the 9999 frame", resp)
	}

	// the security code change re-keys the wire
	resp = atgExchange(t, gauge, "\x01S50400134428168828\x03")
	want = []byte("\x01\r\nI50400\r\n168828\r\n\x03")
	if !bytes.Equal(resp, want) {
		t.Fatalf("S50400:\n got %q\nwant %q", resp, want)
	}
	if resp := hldExchangeSilent(t, gauge, "\x01134428I20100\x03"); resp != nil {
		t.Fatalf("the old code must fall silent after the change, got %q", resp)
	}
	if resp := atgExchange(t, gauge, "\x01168828I20100\x03"); len(resp) == 0 {
		t.Fatal("the new code must answer after the change")
	}
}

// hldExchangeSilent writes a request and reads with a short deadline:
// a silent gauge (the armed security switch refusing a wrong code)
// returns nil rather than blocking until the test timeout.
func hldExchangeSilent(t *testing.T, c net.Conn, request string) []byte {
	t.Helper()
	if _, err := c.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	buf := make([]byte, 512)
	n, err := c.Read(buf)
	_ = c.SetReadDeadline(time.Time{})
	if err != nil {
		return nil
	}
	return buf[:n]
}

// TestAtgHLDSwitchOpen: with the switch open the gauge answers every
// request without a code, exactly as the HLD console does.
func TestAtgHLDSwitchOpen(t *testing.T) {
	st, stop := bootHLD(t, "")
	defer stop()

	gauge := dial(t, st.Addresses()["atg"]).conn
	defer func() { _ = gauge.Close() }()

	resp := atgExchange(t, gauge, "\x01I20503\x03")
	want := []byte("\x01\r\nI20503\r\nTANK    STATUS\r\n  3     ALL FUNCTIONS NORMAL\r\n\x03")
	if !bytes.Equal(resp, want) {
		t.Fatalf("switch open status:\n got %q\nwant %q", resp, want)
	}
}
