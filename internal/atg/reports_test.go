// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// packedData splits a computer format response into the echoed code
// and the data field (everything between the code and the "&&" tag).
func packedData(t *testing.T, resp []byte) (code string, data string) {
	t.Helper()
	if resp[0] != SOH || resp[len(resp)-1] != ETX {
		t.Fatalf("must be a computer format response: %q", resp)
	}
	if sum := checksumSum(t, resp); sum%65536 != 0 {
		t.Fatalf("the checksum must verify, got %d", sum)
	}
	end := bytes.Index(resp, []byte("&&"))
	if end < 0 {
		t.Fatalf("no checksum tag: %q", resp)
	}
	return string(resp[1 : 1+lenCode]), string(resp[1+lenCode : end])
}

// lowStationDoc moves T1 below the tank low threshold (10 percent of
// capacity) so the gauge reports an alarm.
func lowStationDoc() contract.StationDocument {
	doc := stationDoc()
	doc.Tanks[0].OpeningStockML = 2000000 // 10 percent of 30000000 is 3000000
	return doc
}

func newGaugeWithDoc(t *testing.T, doc contract.StationDocument) *Gauge {
	t.Helper()
	st, err := core.Load(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 2027)
	return New(st, clk, "tls2")
}

func TestSystemStatusReportNoAlarms(t *testing.T) {
	g := newGauge(t)
	code, data := packedData(t, g.Handle([]byte("\x01i10100\x03")))
	if code != "i10100" {
		t.Fatalf("the code must be echoed: %q", code)
	}
	if len(data) != 10 {
		t.Fatalf("with no alarms the report is the date only, got %q", data)
	}
	if data != "2701010000" {
		t.Fatalf("want the virtual clock date 2701010000, got %q", data)
	}
}

func TestSystemStatusReportWithTankLowAlarm(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	_, data := packedData(t, g.Handle([]byte("\x01i10100\x03")))
	if want := "2701010000" + "020501"; data != want {
		t.Fatalf("want date plus one tank alarm %q, got %q", want, data)
	}
}

func TestSystemStatusReportDisplayFormat(t *testing.T) {
	g := newGauge(t)
	resp := g.Handle([]byte("\x01I10100\x03"))
	if bytes.Contains(resp, []byte("&&")) {
		t.Fatalf("display format carries no checksum: %q", resp)
	}
	if !bytes.Contains(resp, []byte("ALL FUNCTIONS NORMAL")) {
		t.Fatalf("a healthy station reports all functions normal: %q", resp)
	}
	if !bytes.Contains(resp, []byte("  01-01-27 00:00")) {
		t.Fatalf("the date line must be present: %q", resp)
	}
}

func TestSystemIdentificationReport(t *testing.T) {
	g := newGauge(t)
	code, data := packedData(t, g.Handle([]byte("\x01i10300\x03")))
	if code != "i10300" {
		t.Fatalf("the code must be echoed: %q", code)
	}
	if len(data) != 10+80 {
		t.Fatalf("want date plus four 20 character header lines, got %d characters (%q)", len(data), data)
	}
	if data[:10] != "2701010000" {
		t.Fatalf("want the date first, got %q", data[:10])
	}
	header := data[10:]
	if header[:20] != "Forecourt Sim Statio" {
		t.Fatalf("the first header line is the station name truncated to 20, got %q", header[:20])
	}
	if header[20:80] != strings.Repeat(" ", 60) {
		t.Fatalf("the other header lines are blank, got %q", header[20:])
	}
}

func TestAlarmHistoryReportsNonPriority(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03")) // sync: the tank low alarm occurs

	// The tank low alarm is a warning: it lives in the non priority
	// history, not the priority one.
	_, prio := packedData(t, g.Handle([]byte("\x01i11100\x03")))
	if len(prio) != 10 {
		t.Fatalf("priority history must be empty, got %q", prio)
	}
	_, non := packedData(t, g.Handle([]byte("\x01i11200\x03")))
	// date + AAccNNTTSS + date10 = 10 + 8 + 2 + 10
	if want := "2701010000" + "0200050102" + "2701010000"; non != want {
		t.Fatalf("want one occurred record %q, got %q", want, non)
	}
}

// header80 is the packed 80 character header block of the default
// station doc: the station name clamped to 20, then three blank lines.
var header80 = "Forecourt Sim Statio" + strings.Repeat(" ", 60)

func TestActiveAlarmReport(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	_, data := packedData(t, g.Handle([]byte("\x01i11300\x03")))
	// date + 80 header characters + AAccNNTT + alarm date
	want := "2701010000" + header80 + "02000501" + "2701010000"
	if data != want {
		t.Fatalf("want %q, got %q", want, data)
	}
}

func TestActiveAlarmReportDisplayFormat(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	resp := g.Handle([]byte("\x01I11300\x03"))
	if !bytes.Contains(resp, []byte("ACTIVE ALARM STATUS")) {
		t.Fatalf("the report title must be present: %q", resp)
	}
	if !bytes.Contains(resp, []byte("LOW PRODUCT")) {
		t.Fatalf("the alarm type name must be present: %q", resp)
	}
	if !bytes.Contains(resp, []byte("T 1")) {
		t.Fatalf("the tank must be named: %q", resp)
	}
}

func TestClearedAlarmReportEmptyUntilAClear(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03")) // the alarm occurs

	_, cleared := packedData(t, g.Handle([]byte("\x01i11400\x03")))
	if len(cleared) != 10+len(header80) {
		t.Fatalf("nothing has cleared yet, got %q", cleared)
	}

	// A delivery over the threshold clears the alarm on the next scan.
	if err := g.core.Deliver("T1", 5000000); err != nil {
		t.Fatal(err)
	}
	_, cleared = packedData(t, g.Handle([]byte("\x01i11400\x03")))
	want := "2701010000" + header80 + "0200050101" + "2701010000"
	if cleared != want {
		t.Fatalf("want one cleared record %q, got %q", want, cleared)
	}

	// The alarm stays cleared while the stock stays high.
	_, active := packedData(t, g.Handle([]byte("\x01i11300\x03")))
	if len(active) != 10+len(header80) {
		t.Fatalf("the alarm must stay cleared, got %q", active)
	}
}

func TestAlarmRefiresAfterRecoveryAndRelapse(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03")) // occurs
	if err := g.core.Deliver("T1", 5000000); err != nil {
		t.Fatal(err)
	}
	g.Handle([]byte("\x01i10100\x03")) // clears
	// A large sale drops the stock under the threshold again.
	if err := g.core.RecordSale(&contract.Transaction{FuellingPoint: "FP1", Nozzle: "FP1.1", VolumeML: 6000000}); err != nil {
		t.Fatal(err)
	}
	_, data := packedData(t, g.Handle([]byte("\x01i10100\x03")))
	if want := "2701010000" + "020501"; data != want {
		t.Fatalf("the alarm must refire after a relapse, got %q", data)
	}
	// History: occurred, cleared, occurred again.
	_, non := packedData(t, g.Handle([]byte("\x01i11200\x03")))
	if want := "2701010000" +
		"0200050102" + "2701010000" +
		"0200050101" + "2701010000" +
		"0200050102" + "2701010000"; non != want {
		t.Fatalf("want three history records, got %q", non)
	}
}

// TestAlarmHistoryDisplayPrintsTheProductName: the alarm history row
// prints the product name like its sibling alarm rows (the packed
// layouts carry no description column, the display layout does), and
// never the literal PRODUCT word.
func TestAlarmHistoryDisplayPrintsTheProductName(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03")) // sync: the tank low alarm occurs
	resp := g.Handle([]byte("\x01I11200\x03"))
	if !bytes.Contains(resp, []byte("Gasoline 95")) {
		t.Fatalf("the alarm history row must print the product name like its sibling rows: %q", resp)
	}
	if bytes.Contains(resp, []byte(" T 1 PRODUCT")) {
		t.Fatalf("the row must not carry the literal PRODUCT word: %q", resp)
	}
}
