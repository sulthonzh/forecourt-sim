// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bytes"
	"testing"
)

// The security heuristic and the S50400 carve-out, and the two
// surfaces' answers to a twelve plus character payload that carries a
// security prefix and trailing data.

// secFrame assembles a secured request: SOH, the security code, the
// function code, trailing data, ETX.
func secFrame(security, code, data string) []byte {
	return []byte("\x01" + security + code + data + "\x03")
}

// TestTwelvePlusPayloadRefusedOnTLS2AndIgnoredOnHLD: a twelve plus
// character payload with trailing data splits into security, code and
// data; the tls2 gauge refuses it (the implemented codes carry no
// data field) while the tls-hld gauge answers the report and ignores
// the data.
func TestTwelvePlusPayloadRefusedOnTLS2AndIgnoredOnHLD(t *testing.T) {
	tls2 := newGauge(t)
	if got := tls2.Handle(secFrame("134428", "i20100", "JUNK")); !bytes.Equal(got, BuildErrorResponse()) {
		t.Fatalf("tls2: a known code with a data field must answer the error frame, got %q", got)
	}
	hld := newHLD(t)
	want := hld.Handle(hldFrameBytes("I20100"))
	got := hld.Handle(secFrame("134428", "I20100", "JUNK"))
	if !bytes.Equal(got, want) {
		t.Fatalf("tls-hld: the data must be ignored and the report answered:\n got %q\nwant %q", got, want)
	}
}

// TestTwelveCharHeuristicAndDataCodeCarveOut: a twelve character
// payload on a plain code splits into security plus code (the report
// answers), while the same length on S50400 is data, never a security
// prefix (the dataCodes bypass): the switch-off form answers even
// though it meets the heuristic length.
func TestTwelveCharHeuristicAndDataCodeCarveOut(t *testing.T) {
	hld := newHLD(t)
	got := hld.Handle(secFrame("134428", "I20100", ""))
	want := hld.Handle(hldFrameBytes("I20100"))
	if !bytes.Equal(got, want) {
		t.Fatalf("a twelve character payload must split into security plus code:\n got %q\nwant %q", got, want)
	}
	got = hld.Handle(hldFrameBytes("S50400168828"))
	want = hldFrame("I50400", "168828")
	if !bytes.Equal(got, want) {
		t.Fatalf("the S50400 twelve character payload must stay data (the carve-out):\n got %q\nwant %q", got, want)
	}
}
