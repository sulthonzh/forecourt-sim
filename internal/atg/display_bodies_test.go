// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bytes"
	"testing"
)

// The display format body of every inquire code the gauge serves.
// Only I10100 and I11300 carried display tests before; this table pins
// one distinctive body line per remaining code plus the display
// framing (no checksum tag, the echoed upper case code).

// displaySeeded builds the gauge with one alarm occurred and then
// cleared by a delivery over the threshold, so every alarm report has
// history to show.
func displaySeeded(t *testing.T) *Gauge {
	t.Helper()
	g := newGaugeWithClock(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03")) // the tank low alarm occurs
	if err := g.core.Deliver("T1", 5000000); err != nil {
		t.Fatal(err)
	}
	g.Handle([]byte("\x01i10100\x03")) // the delivery clears it
	return g
}

// TestDisplayBodiesAnswerWithTheirTitles pins the display format body
// of every inquire code: the framing is the display framing and the
// body carries its title line and its distinctive lines.
func TestDisplayBodiesAnswerWithTheirTitles(t *testing.T) {
	cases := []struct {
		code string
		g    func(t *testing.T) *Gauge
		want []string
	}{
		{"I10300", newGauge, []string{"Forecourt Sim Statio"}},
		{"I11100", displaySeeded, []string{" PRIORITY ALARM HISTORY REPORT", " ID DESCRIPTION"}},
		{"I11200", displaySeeded, []string{" NON PRIORITY ALARM HISTORY REPORT", "Gasoline 95", "LOW PRODUCT"}},
		{"I11400", displaySeeded, []string{" CLEARED ALARMS REPORT", "CLEAR"}},
		{"I20100", newGauge, []string{"INVENTORY REPORT", "Gasoline 95"}},
		{"I20200", displaySeeded, []string{"DELIVERY REPORT", "START:", "END:"}},
		{"I20400", newGauge, []string{"SHIFT REPORT", "Gasoline 95"}},
		{"I20500", newGauge, []string{"STATUS REPORT", "ALL FUNCTIONS NORMAL"}},
		{"I20600", displaySeeded, []string{"TANK ALARM HISTORY", "LOW PRODUCT"}},
		{"I23100", newGauge, []string{"FULL INVENTORY REPORT", "FULL VOLUME"}},
		{"I40600", newGauge, []string{" RELAY STATUS: NONE"}},
	}
	for _, tc := range cases {
		g := tc.g(t)
		resp := g.Handle([]byte("\x01" + tc.code + "\x03"))
		if len(resp) == 0 || resp[0] != SOH || resp[len(resp)-1] != ETX {
			t.Fatalf("%s: must be a framed response: %q", tc.code, resp)
		}
		if bytes.Contains(resp, []byte("&&")) {
			t.Fatalf("%s: the display format carries no checksum: %q", tc.code, resp)
		}
		if !bytes.HasPrefix(resp, []byte("\x01"+tc.code)) {
			t.Fatalf("%s: the code must be echoed: %q", tc.code, resp)
		}
		for _, w := range tc.want {
			if !bytes.Contains(resp, []byte(w)) {
				t.Fatalf("%s: the body must carry %q: %q", tc.code, w, resp)
			}
		}
	}
}

// TestAlarmSnapshotRoundTrip: ExportAlarms then ImportAlarms into a
// fresh gauge reproduces every report the alarm state feeds byte for
// byte, when the importing gauge's core sits in the same stock state:
// the active alarms, the full history and the low latches travel.
func TestAlarmSnapshotRoundTrip(t *testing.T) {
	roundTrip := func(t *testing.T, src, dst *Gauge, requests []string) {
		t.Helper()
		snap := src.ExportAlarms()
		dst.ImportAlarms(&snap)
		for _, req := range requests {
			want := src.Handle([]byte(req))
			got := dst.Handle([]byte(req))
			if !bytes.Equal(got, want) {
				t.Fatalf("%q: the imported gauge must answer byte for byte:\n got %q\nwant %q", req, got, want)
			}
		}
	}

	// the active state: the alarm occurred and holds (the stock stays
	// under the threshold, the latch holds on the importing gauge too)
	src := newGaugeWithDoc(t, lowStationDoc())
	src.Handle([]byte("\x01i10100\x03")) // the alarm occurs
	dst := newGaugeWithDoc(t, lowStationDoc())
	roundTrip(t, src, dst, []string{"\x01i10100\x03", "\x01i11200\x03", "\x01i11300\x03", "\x01i20601\x03"})

	// the cleared state: a delivery over the threshold recovers the
	// tank; the importing gauge's core takes the same delivery
	src.Handle([]byte("\x01i10100\x03")) // rescan: nothing changes
	if err := src.core.Deliver("T1", 5000000); err != nil {
		t.Fatal(err)
	}
	src.Handle([]byte("\x01i10100\x03")) // the delivery clears the alarm
	dst2 := newGaugeWithDoc(t, lowStationDoc())
	if err := dst2.core.Deliver("T1", 5000000); err != nil {
		t.Fatal(err)
	}
	roundTrip(t, src, dst2, []string{"\x01i10100\x03", "\x01i11200\x03", "\x01i11300\x03", "\x01i11400\x03", "\x01i20601\x03"})
}
