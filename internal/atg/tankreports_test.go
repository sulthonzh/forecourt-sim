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

// floatField reads one eight character field of a packed record and
// decodes it.
func floatField(t *testing.T, s string) float64 {
	t.Helper()
	v, err := ParseFloat(s)
	if err != nil {
		t.Fatalf("float field %q: %v", s, err)
	}
	return v
}

// wantFloat compares a wire float against an expected value in float32
// precision (the wire carries IEEE 754 single precision).
func wantFloat(t *testing.T, what string, got, want float64) {
	t.Helper()
	if got != float64(float32(want)) {
		t.Fatalf("%s: want %v, got %v", what, want, got)
	}
}

// newGaugeWithClock builds a gauge whose core stamps the ledger with
// the virtual clock (the delivery report needs ledger timestamps).
func newGaugeWithClock(t *testing.T, doc contract.StationDocument) *Gauge {
	t.Helper()
	st, err := core.Load(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 2027)
	st.AttachClock(clk)
	return New(st, clk, "tls2")
}

func TestInventoryReportOneTank(t *testing.T) {
	g := newGauge(t)
	if err := g.core.RecordSale(&contract.Transaction{FuellingPoint: "FP1", Nozzle: "FP1.1", VolumeML: 10000}); err != nil {
		t.Fatal(err)
	}
	code, data := packedData(t, g.Handle([]byte("\x01i20101\x03")))
	if code != "i20101" {
		t.Fatalf("the code must be echoed: %q", code)
	}
	// date + TT p ssss NN + seven float fields
	if len(data) != 10+2+1+4+2+7*8 {
		t.Fatalf("unexpected record length: %q", data)
	}
	if data[10:12] != "01" {
		t.Fatalf("tank number: %q", data[10:12])
	}
	if data[12:13] != "A" {
		t.Fatalf("product code for T1 (first product): %q", data[12])
	}
	if data[13:17] != "0000" {
		t.Fatalf("status bits: %q", data[13:17])
	}
	if data[17:19] != "07" {
		t.Fatalf("field count must be 07: %q", data[17:19])
	}
	f := data[19:]
	wantFloat(t, "volume after a 10000 mL sale", floatField(t, f[0:8]), 19990000)
	wantFloat(t, "TC volume mirrors the volume", floatField(t, f[8:16]), 19990000)
	wantFloat(t, "ullage", floatField(t, f[16:24]), 10010000)
	wantFloat(t, "height is linear over a 300 full scale", floatField(t, f[24:32]), 300*19990000.0/30000000.0)
	wantFloat(t, "water", floatField(t, f[32:40]), 0)
	wantFloat(t, "temperature", floatField(t, f[40:48]), 25)
	wantFloat(t, "water volume", floatField(t, f[48:56]), 0)
}

func TestInventoryReportAllTanks(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i20100\x03")))
	recLen := 2 + 1 + 4 + 2 + 7*8
	if len(data) != 10+3*recLen {
		t.Fatalf("want three tank records, got %q", data)
	}
	for i, want := range []struct {
		no     string
		prod   byte
		volume float64
	}{
		{"01", 'A', 20000000},
		{"02", 'B', 15000000},
		{"03", 'C', 10000000},
	} {
		rec := data[10+i*recLen : 10+(i+1)*recLen]
		if rec[0:2] != want.no {
			t.Fatalf("record %d tank number: want %s, got %s", i, want.no, rec[0:2])
		}
		if rec[2] != want.prod {
			t.Fatalf("record %d product code: want %c, got %c", i, want.prod, rec[2])
		}
		wantFloat(t, "volume", floatField(t, rec[9+0*8:9+1*8]), want.volume)
	}
}

func TestInventoryReportUnknownTankFilledWithQuestionMarks(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i20199\x03")))
	if len(data) != 10+2+1+4+2+7*8 {
		t.Fatalf("want one record for the inactive tank, got %q", data)
	}
	rec := data[10:]
	if rec[0:2] != "99" || rec[2] != '?' || rec[3:7] != "????" {
		t.Fatalf("the inactive tank record must be filled with question marks: %q", rec)
	}
	if strings.Count(rec[9:], "????????") != 7 {
		t.Fatalf("the float fields must be question marks: %q", rec[9:])
	}
}

func TestDeliveryReportBeforeAnyDelivery(t *testing.T) {
	g := newGaugeWithClock(t, stationDoc())
	_, data := packedData(t, g.Handle([]byte("\x01i20201\x03")))
	// date + TT p dd with no delivery records
	if len(data) != 10+2+1+2 {
		t.Fatalf("want the no data form, got %q", data)
	}
	if data[10:12] != "01" || data[12] != 'A' || data[13:15] != "00" {
		t.Fatalf("want tank 01, product A, zero deliveries: %q", data)
	}
}

func TestDeliveryReportAfterADelivery(t *testing.T) {
	g := newGaugeWithClock(t, stationDoc())
	if err := g.core.Deliver("T1", 5000000); err != nil {
		t.Fatal(err)
	}
	_, data := packedData(t, g.Handle([]byte("\x01i20201\x03")))
	// date + TT p dd + start10 end10 NN + ten float fields
	if len(data) != 10+2+1+2+10+10+2+10*8 {
		t.Fatalf("unexpected delivery record length: %q", data)
	}
	if data[13:15] != "01" {
		t.Fatalf("delivery count: %q", data[13:15])
	}
	start, end := data[15:25], data[25:35]
	if start != "2701010000" || end != "2701010000" {
		t.Fatalf("the delivery timestamps: start %q end %q", start, end)
	}
	if data[35:37] != "0A" {
		t.Fatalf("field count must be 0A: %q", data[35:37])
	}
	f := data[37:]
	wantFloat(t, "starting volume", floatField(t, f[0:8]), 20000000)
	wantFloat(t, "ending volume", floatField(t, f[32:40]), 25000000)
	wantFloat(t, "ending height", floatField(t, f[72:80]), 250)
}

func TestShiftInventoryReport(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i20401\x03")))
	// date + TT p ss NN + thirteen float fields
	if len(data) != 10+2+1+2+2+13*8 {
		t.Fatalf("unexpected shift record length: %q", data)
	}
	if data[13:15] != "01" {
		t.Fatalf("the simulator runs shift 01: %q", data[13:15])
	}
	if data[15:17] != "0D" {
		t.Fatalf("field count must be 0D: %q", data[15:17])
	}
	f := data[17:]
	wantFloat(t, "start volume", floatField(t, f[0:8]), 20000000)
	wantFloat(t, "start ullage", floatField(t, f[8:16]), 10000000)
	wantFloat(t, "end volume", floatField(t, f[6*8:7*8]), 20000000)
	wantFloat(t, "total value is not modelled", floatField(t, f[12*8:13*8]), 0)
}

func TestTankStatusReport(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i20501\x03")))
	if want := "2701010000" + "01" + "00"; data != want {
		t.Fatalf("a healthy tank has no active alarms: want %q, got %q", want, data)
	}
}

func TestTankStatusReportWithAlarm(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	_, data := packedData(t, g.Handle([]byte("\x01i20501\x03")))
	if want := "2701010000" + "01" + "01" + "05"; data != want {
		t.Fatalf("want the low product alarm: %q", data)
	}
}

func TestTankAlarmHistoryReport(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	_, data := packedData(t, g.Handle([]byte("\x01i20601\x03")))
	// date + TT + decimal count + one occurrence: date10 + aaaa
	if want := "2701010000" + "01" + "01" + "2701010000" + "0005"; data != want {
		t.Fatalf("want one tank alarm occurrence: %q", data)
	}
}

func TestFullInventoryReport(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i23100\x03")))
	recLen := 2 + 1 + 4 + 2 + 13*8
	if len(data) != 10+3*recLen {
		t.Fatalf("want three full inventory records, got %d characters", len(data))
	}
	rec := data[10 : 10+recLen]
	if rec[2] != 'A' || rec[7:9] != "0D" {
		t.Fatalf("product code and field count: %q", rec)
	}
	f := rec[9:]
	wantFloat(t, "volume", floatField(t, f[0:8]), 20000000)
	wantFloat(t, "TC volume", floatField(t, f[8:16]), 20000000)
	wantFloat(t, "ullage", floatField(t, f[16:24]), 10000000)
	wantFloat(t, "full volume is the capacity", floatField(t, f[7*8:8*8]), 30000000)
	wantFloat(t, "net volume mirrors the volume", floatField(t, f[8*8:9*8]), 20000000)
	wantFloat(t, "mass is not modelled", floatField(t, f[10*8:11*8]), 0)
}

func TestRelayStatusReport(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i40600\x03")))
	if len(data) != 10 {
		t.Fatalf("the simulator has no relays, want the date only: %q", data)
	}
}

func TestTankReportsRejectNonNumericSelector(t *testing.T) {
	g := newGauge(t)
	for _, req := range []string{"\x01i201XX\x03", "\x01i202ab\x03", "\x01i231zz\x03"} {
		if got := g.Handle([]byte(req)); !bytes.Equal(got, BuildErrorResponse()) {
			t.Fatalf("%q: a non numeric selector is an unknown function, got %q", req, got)
		}
	}
}

// TestFullInventoryReportUnknownTankFilledWithQuestionMarks: the I231
// unknown-tank record carries the question mark fill like I201's,
// with the thirteen float fields question marked.
func TestFullInventoryReportUnknownTankFilledWithQuestionMarks(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i23199\x03")))
	if len(data) != 10+2+1+4+2+13*8 {
		t.Fatalf("want one unknown-tank record, got %q", data)
	}
	rec := data[10:]
	if rec[0:2] != "99" || rec[2] != '?' || rec[3:7] != "????" || rec[7:9] != "0D" {
		t.Fatalf("the unknown tank record must carry the question mark fill: %q", rec)
	}
	if strings.Count(rec[9:], "????????") != 13 {
		t.Fatalf("the thirteen float fields must be question marks: %q", rec[9:])
	}
}

// TestDeliveryReportUnknownTankAnswersTTQuestionMarkZeroZero: the
// I202 unknown-tank form is TT?00, the zero delivery count.
func TestDeliveryReportUnknownTankAnswersTTQuestionMarkZeroZero(t *testing.T) {
	g := newGauge(t)
	_, data := packedData(t, g.Handle([]byte("\x01i20299\x03")))
	if want := "2701010000" + "99?00"; data != want {
		t.Fatalf("want the TT?00 record %q, got %q", want, data)
	}
}

// TestNumericUnknownSelectorsAnswerDateOnlyBodies: I204, I205 and
// I206 with a numeric selector no configured tank carries answer the
// date and nothing else (the unknown tank has no shift, status or
// alarm history; only I201, I202 and I231 carry an unknown-tank fill).
func TestNumericUnknownSelectorsAnswerDateOnlyBodies(t *testing.T) {
	g := newGauge(t)
	for _, req := range []string{"\x01i20499\x03", "\x01i20599\x03", "\x01i20699\x03"} {
		_, data := packedData(t, g.Handle([]byte(req)))
		if want := "2701010000"; data != want {
			t.Fatalf("%q: want the date only %q, got %q", req, want, data)
		}
	}
}

// TestRelayStatusIgnoresTheSelector: I406 carries no relay state, so
// the selector changes nothing: every selector answers the date only.
func TestRelayStatusIgnoresTheSelector(t *testing.T) {
	g := newGauge(t)
	for _, req := range []string{"\x01i40600\x03", "\x01i40601\x03", "\x01i40699\x03"} {
		_, data := packedData(t, g.Handle([]byte(req)))
		if want := "2701010000"; data != want {
			t.Fatalf("%q: want the date only %q, got %q", req, want, data)
		}
	}
}
