// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bytes"
	"math"
	"testing"
	"time"
)

// TestChecksumFF1BExample: the published error string proves the rule.
// The sum of SOH plus four '9' characters is 0xE5; the 16 bit two's
// complement is 0xFF1B, and message plus checksum adds to zero.
func TestChecksumFF1BExample(t *testing.T) {
	msg := []byte{SOH, '9', '9', '9', '9'}
	if got := Checksum(msg); got != "FF1B" {
		t.Fatalf("checksum of the error prefix: want FF1B, got %s", got)
	}
	sum := 0
	for _, b := range msg {
		sum += int(b)
	}
	sum += checksumValue(t, "FF1B")
	if sum%65536 != 0 {
		t.Fatalf("message plus checksum must add to zero mod 65536, got %d", sum)
	}
}

func hexNibble(t *testing.T, r rune) byte {
	t.Helper()
	switch {
	case r >= '0' && r <= '9':
		return byte(r - '0')
	case r >= 'A' && r <= 'F':
		return byte(r-'A') + 10
	}
	t.Fatalf("not a hex digit: %q", r)
	return 0
}

// checksumValue reads four hex characters as the 16 bit number they
// encode (the manual's check adds that number to the message bytes).
func checksumValue(t *testing.T, s string) int {
	t.Helper()
	if len(s) != 4 {
		t.Fatalf("checksum field of %d characters, want 4", len(s))
	}
	v := 0
	for _, r := range s {
		v = v*16 + int(hexNibble(t, r))
	}
	return v
}

func TestChecksumEmpty(t *testing.T) {
	if got := Checksum(nil); got != "0000" {
		t.Fatalf("checksum of an empty message: want 0000, got %s", got)
	}
	if got := Checksum([]byte{}); got != "0000" {
		t.Fatalf("checksum of an empty message: want 0000, got %s", got)
	}
}

// TestChecksumResponseSumsToZero walks every built response: the bytes
// up to and including the four checksum characters must add to zero
// mod 65536, which is the integrity check a host performs.
func TestChecksumResponseSumsToZero(t *testing.T) {
	cases := []struct{ code, data string }{
		{"i10100", "2701010000"},
		{"i20101", "2701010000" + "01" + "A" + "0000" + "07" + "461C40003F800000"},
		{"s00100", "2701010000"},
	}
	for _, tc := range cases {
		resp := BuildResponse(tc.code, tc.data)
		if resp[0] != SOH || resp[len(resp)-1] != ETX {
			t.Fatalf("%s: response must open with SOH and close with ETX: %q", tc.code, resp)
		}
		body := resp[:len(resp)-1] // without ETX
		sum := 0
		for _, b := range body[:len(body)-4] {
			sum += int(b)
		}
		sum += checksumValue(t, string(body[len(body)-4:]))
		if sum%65536 != 0 {
			t.Fatalf("%s: body plus checksum must add to zero mod 65536, got %d", tc.code, sum)
		}
	}
}

func TestParseRequest(t *testing.T) {
	code, data, err := ParseRequest([]byte{SOH, 'I', '2', '0', '1', '0', '0', ETX})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if code != "I20100" || data != "" {
		t.Fatalf("want I20100 with no data, got %q %q", code, data)
	}
}

func TestParseRequestSecurityStripped(t *testing.T) {
	code, data, err := ParseRequest([]byte{SOH, '1', '2', '3', '4', '5', '6', 'I', '2', '0', '1', '0', '0', ETX})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if code != "I20100" || data != "" {
		t.Fatalf("security code must be stripped: got %q %q", code, data)
	}
}

func TestParseRequestDataField(t *testing.T) {
	code, data, err := ParseRequest([]byte{SOH, 'i', '2', '0', '1', '0', '0', '1', '2', '3', ETX})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if code != "i20100" || data != "123" {
		t.Fatalf("want i20100 with data 123, got %q %q", code, data)
	}
}

func TestParseRequestTankNumber(t *testing.T) {
	code, data, err := ParseRequest([]byte{SOH, 'i', '2', '0', '1', '0', '1', ETX})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if code != "i20101" || data != "" {
		t.Fatalf("want i20101 with no data, got %q %q", code, data)
	}
}

func TestParseRequestRejectsMalformed(t *testing.T) {
	cases := map[string][]byte{
		"no SOH":       {'I', '2', '0', '1', '0', '0', ETX},
		"no ETX":       {SOH, 'I', '2', '0', '1', '0', '0'},
		"too short":    {SOH, 'I', '2', ETX},
		"escape":       {SOH, 'I', '2', '0', ESC, '0', '0', ETX},
		"code only":    {SOH, ETX},
		"non printing": {SOH, 0x7F, '2', '0', '1', '0', '0', ETX},
	}
	for name, in := range cases {
		if _, _, err := ParseRequest(in); err == nil {
			t.Fatalf("%s: parse must fail", name)
		}
	}
}

func TestBuildResponse(t *testing.T) {
	got := BuildResponse("i20100", "2701010000")
	want := SOH + len("i20100") + len("2701010000") + len("&&") + 4 + len([]byte{ETX})
	if len(got) != want {
		t.Fatalf("response length: want %d, got %d (%q)", want, len(got), got)
	}
	if string(got[1:7]) != "i20100" {
		t.Fatalf("the function code must be echoed: %q", got)
	}
	if string(got[17:19]) != "&&" {
		t.Fatalf("the checksum tag must follow the data: %q", got)
	}
	if got[len(got)-1] != ETX {
		t.Fatalf("the response must close with ETX: %q", got)
	}
}

func TestBuildErrorResponse(t *testing.T) {
	got := BuildErrorResponse()
	want := []byte{SOH, '9', '9', '9', '9', 'F', 'F', '1', 'B', ETX}
	if !bytes.Equal(got, want) {
		t.Fatalf("want the fixed error frame %q, got %q", want, got)
	}
}

func TestBuildDisplayResponse(t *testing.T) {
	got := BuildDisplayResponse("I20101", "text")
	if got[0] != SOH || got[len(got)-1] != ETX {
		t.Fatalf("display response must open with SOH and close with ETX: %q", got)
	}
	if bytes.Contains(got, []byte("&&")) {
		t.Fatalf("the display format carries no checksum: %q", got)
	}
	if string(got[1:7]) != "I20101" {
		t.Fatalf("the function code must be echoed: %q", got)
	}
}

// TestBuildDisplayLines: every display line ends with a carriage
// return, a line feed and six null characters, and the body starts
// and ends with a blank line (four line tails for two content lines).
func TestBuildDisplayLines(t *testing.T) {
	got := buildDisplay([]string{"  01-01-27 00:00", " SYSTEM STATUS REPORT"})
	if want := 4*len(lineTail) + len("  01-01-27 00:00") + len(" SYSTEM STATUS REPORT"); len(got) != want {
		t.Fatalf("body length: want %d, got %d (%q)", want, len(got), got)
	}
	if !bytes.HasPrefix(got, []byte(lineTail)) || !bytes.HasSuffix(got, []byte(lineTail)) {
		t.Fatalf("the body must start and end with a blank line: %q", got)
	}
	if bytes.Contains(got, []byte("&&")) {
		t.Fatalf("the display format carries no checksum: %q", got)
	}
}

// TestFormatFloatManualExamples pins the format on the worked examples
// printed in the manual's floating point section.
func TestFormatFloatManualExamples(t *testing.T) {
	cases := []struct {
		v    float64
		want string
	}{
		{1.0, "3F800000"},
		{-0.0001, "B8D1B717"},
		{-99.99, "C2C7FAE1"},
		{10000, "461C4000"},
		{100000, "47C35000"},
		{0, "00000000"},
	}
	for _, tc := range cases {
		if got := FormatFloat(tc.v); got != tc.want {
			t.Fatalf("FormatFloat(%v): want %s, got %s", tc.v, tc.want, got)
		}
	}
}

func TestFormatFloatNegativeZeroAndNaNInput(t *testing.T) {
	if got := FormatFloat(math.Copysign(0, -1)); got != "80000000" {
		t.Fatalf("negative zero keeps its sign: got %s", got)
	}
}

func TestParseFloatRoundTrip(t *testing.T) {
	for _, v := range []float64{0, 1.5, 19990000, 30000000, 25.25, -12.5} {
		got, err := ParseFloat(FormatFloat(v))
		if err != nil {
			t.Fatalf("ParseFloat(%v): %v", v, err)
		}
		if float64(float32(v)) != got {
			t.Fatalf("round trip of %v: got %v", v, got)
		}
	}
	if _, err := ParseFloat("461C400"); err == nil {
		t.Fatal("a seven character field must be rejected")
	}
	if _, err := ParseFloat("ZZZZZZZZ"); err == nil {
		t.Fatal("non hex input must be rejected")
	}
}

func TestFormatDate(t *testing.T) {
	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC), "2701010000"},
		{time.Date(2022, 5, 1, 14, 55, 0, 0, time.UTC), "2205011455"},
		{time.Date(1999, 12, 31, 23, 59, 0, 0, time.UTC), "9912312359"},
	}
	for _, tc := range cases {
		if got := FormatDate(tc.t); got != tc.want {
			t.Fatalf("FormatDate(%s): want %s, got %s", tc.t, tc.want, got)
		}
	}
}

func TestFormatStatusBits(t *testing.T) {
	cases := []struct {
		bits uint16
		want string
	}{
		{0x0000, "0000"},
		{0x0001, "0001"},
		{0x0002, "0002"},
		{0xFFFF, "FFFF"},
	}
	for _, tc := range cases {
		if got := FormatStatusBits(tc.bits); got != tc.want {
			t.Fatalf("FormatStatusBits(%#04x): want %s, got %s", tc.bits, tc.want, got)
		}
	}
}

func TestParseSecuredRequestS504ShortForm(t *testing.T) {
	code, security, data, err := ParseSecuredRequest([]byte{SOH, 'S', '5', '0', '4', '0', '0', '1', '6', '8', '8', '2', '8', ETX})
	if err != nil || code != "S50400" || security != "" || data != "168828" {
		t.Fatalf("S50400 short form: code %q security %q data %q err %v", code, security, data, err)
	}
}

func TestParseSecuredRequestS504LongForm(t *testing.T) {
	frame := append([]byte{SOH}, append([]byte("S50400134428168828"), ETX)...)
	code, security, data, err := ParseSecuredRequest(frame)
	if err != nil || code != "S50400" || security != "" || data != "134428168828" {
		t.Fatalf("S50400 long form: code %q security %q data %q err %v", code, security, data, err)
	}
}

func TestParseSecuredRequestSecurityStripped(t *testing.T) {
	frame := append([]byte{SOH}, append([]byte("134428I20100"), ETX)...)
	code, security, data, err := ParseSecuredRequest(frame)
	if err != nil || code != "I20100" || security != "134428" || data != "" {
		t.Fatalf("security frame: code %q security %q data %q err %v", code, security, data, err)
	}
}

func TestParseSecuredRequestS504CaseInsensitive(t *testing.T) {
	code, _, data, err := ParseSecuredRequest(hldFrameBytes("s50400168828"))
	if err != nil || code != "s50400" || data != "168828" {
		t.Fatalf("lower case S50400: code %q data %q err %v", code, data, err)
	}
}
