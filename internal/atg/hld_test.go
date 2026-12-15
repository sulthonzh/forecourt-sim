// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bytes"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// newHLD boots a tls-hld gauge over the standard test station: three
// tanks at two thirds, three fifths and one half of capacity, so the
// probe heights are 200.0, 180.0 and 150.0 and every temperature is
// the product convention 25.0 degrees.
func newHLD(t *testing.T) *Gauge {
	t.Helper()
	st, err := core.Load(stationDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 2027)
	return New(st, clk, ProfileTLSHLD)
}

// hldFrame assembles the HLD response layout: SOH, CRLF, the echoed
// upper case code, CRLF, one CRLF between the report lines, a final
// CRLF, ETX. The layout carries no checksum.
func hldFrame(code string, lines ...string) []byte {
	out := []byte{SOH, '\r', '\n'}
	out = append(out, code...)
	for _, l := range lines {
		out = append(out, '\r', '\n')
		out = append(out, l...)
	}
	return append(out, '\r', '\n', ETX)
}

// hldFrameBytes requests a code with the plain frame: SOH, the code,
// ETX.
func hldFrameBytes(code string) []byte {
	return append([]byte{SOH}, append([]byte(code), ETX)...)
}

func TestHLDInventoryLayoutAllTanks(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("I20100"))
	want := hldFrame("I20100",
		"TANK    HEIGHT    WATER    TEMP",
		"  1      200.0      0.0     25.00",
		"  2      180.0      0.0     25.00",
		"  3      150.0      0.0     25.00")
	if !bytes.Equal(resp, want) {
		t.Fatalf("I20100:\n got %q\nwant %q", resp, want)
	}
}

func TestHLDInventorySingleTank(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("I20102"))
	want := hldFrame("I20102",
		"TANK    HEIGHT    WATER    TEMP",
		"  2      180.0      0.0     25.00")
	if !bytes.Equal(resp, want) {
		t.Fatalf("I20102:\n got %q\nwant %q", resp, want)
	}
}

func TestHLDCaseInsensitiveUppercaseEcho(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("i20100"))
	want := hldFrame("I20100",
		"TANK    HEIGHT    WATER    TEMP",
		"  1      200.0      0.0     25.00",
		"  2      180.0      0.0     25.00",
		"  3      150.0      0.0     25.00")
	if !bytes.Equal(resp, want) {
		t.Fatalf("i20100 must answer as I20100:\n got %q\nwant %q", resp, want)
	}
}

func TestHLDStatusLayoutAllTanks(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("I20500"))
	want := hldFrame("I20500",
		"TANK    STATUS",
		"  1     ALL FUNCTIONS NORMAL",
		"  2     ALL FUNCTIONS NORMAL",
		"  3     ALL FUNCTIONS NORMAL")
	if !bytes.Equal(resp, want) {
		t.Fatalf("I20500:\n got %q\nwant %q", resp, want)
	}
}

func TestHLDStatusSingleTank(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("I20503"))
	want := hldFrame("I20503",
		"TANK    STATUS",
		"  3     ALL FUNCTIONS NORMAL")
	if !bytes.Equal(resp, want) {
		t.Fatalf("I20503:\n got %q\nwant %q", resp, want)
	}
}

func TestHLDUnknownCodeAnswers9999(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("I10100"))
	want := []byte{SOH, '9', '9', '9', '9', ETX}
	if !bytes.Equal(resp, want) {
		t.Fatalf("an unknown code must answer the bare 9999 frame:\n got %q\nwant %q", resp, want)
	}
}

func TestHLDUnknownTankSelectorAnswers9999(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("I20107"))
	want := []byte{SOH, '9', '9', '9', '9', ETX}
	if !bytes.Equal(resp, want) {
		t.Fatalf("a selector past the last tank must answer the 9999 frame:\n got %q\nwant %q", resp, want)
	}
}

func TestHLDSecurityChangeSwitchOff(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("S50400168828"))
	want := hldFrame("I50400", "168828")
	if !bytes.Equal(resp, want) {
		t.Fatalf("S50400 switch off:\n got %q\nwant %q", resp, want)
	}
	// the change took effect: with the switch still off, requests
	// keep answering without a code
	if got := g.Handle(hldFrameBytes("I20100")); len(got) == 0 {
		t.Fatal("the switch is off; requests must still answer")
	}
}

func TestHLDSecurityChangeSwitchOn(t *testing.T) {
	g := newHLD(t)
	g.SetSecurity("134428")
	resp := g.Handle(hldFrameBytes("S50400134428168828"))
	want := hldFrame("I50400", "168828")
	if !bytes.Equal(resp, want) {
		t.Fatalf("S50400 switch on:\n got %q\nwant %q", resp, want)
	}
	// the new code is now required: the old one falls silent
	if got := g.Handle([]byte{SOH, '1', '3', '4', '4', '2', '8', 'I', '2', '0', '1', '0', '0', ETX}); got != nil {
		t.Fatalf("the old code must fall silent after the change, got %q", got)
	}
	if got := g.Handle([]byte{SOH, '1', '6', '8', '8', '2', '8', 'I', '2', '0', '1', '0', '0', ETX}); len(got) == 0 {
		t.Fatal("the new code must answer")
	}
}

func TestHLDSecuritySwitchSilence(t *testing.T) {
	g := newHLD(t)
	g.SetSecurity("134428")
	if got := g.Handle(hldFrameBytes("I20100")); got != nil {
		t.Fatalf("a request without a code must fall silent, got %q", got)
	}
	wrong := append([]byte{SOH}, append([]byte("999999I20100"), ETX)...)
	if got := g.Handle(wrong); got != nil {
		t.Fatalf("a request with a wrong code must fall silent, got %q", got)
	}
	right := append([]byte{SOH}, append([]byte("134428I20100"), ETX)...)
	if got := g.Handle(right); len(got) == 0 {
		t.Fatal("a request with the correct code must answer")
	}
	// a wrong old code on S50400 is silence, not an error frame
	if got := g.Handle(hldFrameBytes("S50400123456168828")); got != nil {
		t.Fatalf("S50400 with a wrong old code must fall silent, got %q", got)
	}
}

func TestHLDSecurityChangeRejectsNonNumeric(t *testing.T) {
	g := newHLD(t)
	resp := g.Handle(hldFrameBytes("S50400ABCDEF"))
	want := []byte{SOH, '9', '9', '9', '9', ETX}
	if !bytes.Equal(resp, want) {
		t.Fatalf("a non numeric new code must answer the 9999 frame:\n got %q\nwant %q", resp, want)
	}
}

// noTanksDoc is the station document without tanks: the console's
// empty site.
func noTanksDoc() contract.StationDocument {
	doc := stationDoc()
	doc.Tanks = nil
	return doc
}

// newHLDNoTanks boots the tls-hld gauge over the empty site.
func newHLDNoTanks(t *testing.T) *Gauge {
	t.Helper()
	st, err := core.Load(noTanksDoc(), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.New(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 2027)
	return New(st, clk, ProfileTLSHLD)
}

// TestHLDStatusNoTanksConfigured: a station without tanks answers the
// single NO TANKS CONFIGURED line the console documents.
func TestHLDStatusNoTanksConfigured(t *testing.T) {
	g := newHLDNoTanks(t)
	resp := g.Handle(hldFrameBytes("I20500"))
	want := hldFrame("I20500", "NO TANKS CONFIGURED")
	if !bytes.Equal(resp, want) {
		t.Fatalf("the empty site must answer NO TANKS CONFIGURED:\n got %q\nwant %q", resp, want)
	}
}
