// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bytes"
	"testing"
)

func TestAlarmResetClearsActiveAlarms(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	_, data := packedData(t, g.Handle([]byte("\x01i10100\x03")))
	if data != "2701010000020501" {
		t.Fatalf("the tank low alarm must be active before the reset: %q", data)
	}

	// The remote alarm reset answers with its own date stamp.
	code, data := packedData(t, g.Handle([]byte("\x01s00300\x03")))
	if code != "s00300" || data != "2701010000" {
		t.Fatalf("want s00300 with the date, got %q %q", code, data)
	}

	// The active alarm report is empty afterwards...
	_, active := packedData(t, g.Handle([]byte("\x01i11300\x03")))
	if len(active) != 10+len(header80) {
		t.Fatalf("the active alarm report must be empty after a reset: %q", active)
	}
	_, status := packedData(t, g.Handle([]byte("\x01i10100\x03")))
	if len(status) != 10 {
		t.Fatalf("the system status must be quiet after a reset: %q", status)
	}

	// ...and the cleared report carries the clear record.
	_, cleared := packedData(t, g.Handle([]byte("\x01i11400\x03")))
	if want := "2701010000" + header80 + "0200050101" + "2701010000"; cleared != want {
		t.Fatalf("want one cleared record: %q", cleared)
	}
}

func TestAlarmResetStaysQuietWhileTheConditionHolds(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03"))
	g.Handle([]byte("\x01s00300\x03"))
	// The stock is still under the threshold: no refire without a
	// recovery in between.
	_, data := packedData(t, g.Handle([]byte("\x01i10100\x03")))
	if len(data) != 10 {
		t.Fatalf("a reset alarm must stay off while the tank is still low: %q", data)
	}
	// History holds exactly the occurred and the cleared record.
	_, non := packedData(t, g.Handle([]byte("\x01i11200\x03")))
	if want := "2701010000" +
		"0200050102" + "2701010000" +
		"0200050101" + "2701010000"; non != want {
		t.Fatalf("want two history records: %q", non)
	}
}

func TestColdStartResetsTheGauge(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03")) // the alarm occurs
	code, data := packedData(t, g.Handle([]byte("\x01s00100\x03")))
	if code != "s00100" || data != "2701010000" {
		t.Fatalf("want s00100 with the date, got %q %q", code, data)
	}

	// The history is wiped and the condition re-alarms on the next
	// scan: the gauge is back at its power-up state.
	_, non := packedData(t, g.Handle([]byte("\x01i11200\x03")))
	if want := "2701010000" + "0200050102" + "2701010000"; non != want {
		t.Fatalf("after a cold start only the fresh occurrence may remain: %q", non)
	}
	_, cleared := packedData(t, g.Handle([]byte("\x01i11400\x03")))
	if len(cleared) != 10+len(header80) {
		t.Fatalf("a cold start clears the history: %q", cleared)
	}
}

func TestControlFunctionsAnswerBothFormats(t *testing.T) {
	g := newGaugeWithDoc(t, lowStationDoc())
	g.Handle([]byte("\x01i10100\x03"))
	for _, tc := range []struct {
		req      string
		computer bool
		echo     string
	}{
		{"\x01S00100\x03", false, "S00100"},
		{"\x01s00100\x03", true, "s00100"},
		{"\x01S00300\x03", false, "S00300"},
		{"\x01s00300\x03", true, "s00300"},
	} {
		resp := g.Handle([]byte(tc.req))
		if resp[0] != SOH || resp[len(resp)-1] != ETX {
			t.Fatalf("%q: must be a framed response: %q", tc.req, resp)
		}
		hasTag := bytes.Contains(resp, []byte("&&"))
		if hasTag != tc.computer {
			t.Fatalf("%q: checksum tag presence must follow the format: %q", tc.req, resp)
		}
		if !bytes.Contains(resp, []byte(tc.echo)) {
			t.Fatalf("%q: the code must be echoed: %q", tc.req, resp)
		}
		if tc.computer {
			if sum := checksumSum(t, resp); sum%65536 != 0 {
				t.Fatalf("%q: the checksum must verify", tc.req)
			}
		}
	}
}
