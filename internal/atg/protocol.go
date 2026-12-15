// SPDX-License-Identifier: Apache-2.0
// Package atg simulates the tank gauge: the one device whose wire
// format is public at byte level. The gauge speaks the Veeder-Root
// serial format (as published for the TLS2 generation of consoles)
// over TCP and reads its truth from the station core and the virtual
// clock. Requests are SOH, an optional six character security code, a
// six character function code, optional data, ETX. Computer format
// responses are SOH, the echoed function code, packed data, the "&&"
// tag, a four character hexadecimal checksum, ETX; display format
// responses carry formatted text and no checksum.
package atg

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// The control characters of the serial format, carried unchanged over
// TCP by the consoles with a TCP module.
const (
	SOH = 0x01 // start of header
	ETX = 0x03 // end of text
	ESC = 0x1B // escape discards the request in progress

	// lenSecurity is the length of the optional security code. A
	// payload of twelve or more characters opens with it; the
	// implemented function codes are at most eight characters, so any
	// longer payload can only be security code plus command.
	lenSecurity = 6
	// lenCode is the length of the six character function code.
	lenCode = 6
)

// Checksum renders the 16 bit two's complement of the sum of the
// message bytes (including the control characters) as four ASCII hex
// digits. Adding the message bytes and the checksum gives zero modulo
// 65536; overflows are ignored.
func Checksum(msg []byte) string {
	sum := 0
	for _, b := range msg {
		sum += int(b)
	}
	return fmt.Sprintf("%04X", uint16(0)-uint16(sum))
}

// ParseRequest strips SOH, the optional six character security code
// and ETX, and returns the six character function code with its case
// preserved plus the data field (possibly empty). A payload shorter
// than twelve characters is a bare function code and data; twelve or
// more opens with a security code. Malformed frames (wrong control
// characters, a runt, an escape byte, non printable characters) are
// refused: the console answers only well formed commands.
// dataCodes are the function codes whose payload after the code is
// data rather than an optional security code. The HLD console
// documents S50400 as carrying the old and new security codes itself.
var dataCodes = map[string]bool{"S50400": true}

// ParseSecuredRequest parses a request that may carry the optional
// six character serial security code, returning the function code,
// the security code found (empty when absent) and any data. A data
// code is recognised first: its payload is data, never a security
// prefix, so the switch-off S50400 form (whose payload is exactly
// twelve characters) cannot collide with the security heuristic.
func ParseSecuredRequest(b []byte) (functionCode, security, data string, err error) {
	if len(b) < 1+lenCode+1 {
		// shortest well formed frame: SOH, six code characters, ETX
		return "", "", "", fmt.Errorf("request of %d bytes is too short", len(b))
	}
	if b[0] != SOH {
		return "", "", "", fmt.Errorf("request does not open with SOH")
	}
	if b[len(b)-1] != ETX {
		return "", "", "", fmt.Errorf("request does not close with ETX")
	}
	payload := b[1 : len(b)-1]
	for _, c := range payload {
		if c < 0x20 || c > 0x7E {
			return "", "", "", fmt.Errorf("payload byte %#02x is not a printable character", c)
		}
	}
	if len(payload) < lenCode {
		return "", "", "", fmt.Errorf("payload of %d characters is shorter than a function code", len(payload))
	}
	code := string(payload[:lenCode])
	if dataCodes[strings.ToUpper(code)] {
		return code, "", string(payload[lenCode:]), nil
	}
	if len(payload) >= 2*lenSecurity {
		return string(payload[lenSecurity : lenSecurity+lenCode]), string(payload[:lenSecurity]), string(payload[lenSecurity+lenCode:]), nil
	}
	return code, "", string(payload[lenCode:]), nil
}

// ParseRequest parses a frame and discards the optional serial
// security code: the stage B gauges ignore it.
func ParseRequest(b []byte) (functionCode string, data string, err error) {
	code, _, data, err := ParseSecuredRequest(b)
	return code, data, err
}

// BuildResponse builds the computer format response: SOH, the echoed
// function code, the packed data, the "&&" tag, the four character
// checksum over everything before it, ETX.
func BuildResponse(functionCode, data string) []byte {
	head := []byte{SOH}
	head = append(head, functionCode...)
	head = append(head, data...)
	head = append(head, '&', '&')
	out := append(head, Checksum(head)...)
	return append(out, ETX)
}

// BuildDisplayResponse builds the display format response: SOH, the
// echoed function code, the formatted text, ETX. There is no checksum.
func BuildDisplayResponse(functionCode, text string) []byte {
	out := []byte{SOH}
	out = append(out, functionCode...)
	out = append(out, text...)
	return append(out, ETX)
}

// BuildErrorResponse is the fixed answer to an unrecognized function
// code: the four character "not understood" code followed by the
// checksum of the error string itself, with no data and no tag.
func BuildErrorResponse() []byte {
	head := []byte{SOH, '9', '9', '9', '9'}
	out := append(head, Checksum(head)...)
	return append(out, ETX)
}

// FormatFloat renders v as the eight nibble ASCII hexadecimal form of
// its IEEE 754 single precision value, nibbles in order 1 through 8.
// The all zero field represents 0.0 by convention (which the direct
// bit pattern of 0.0 satisfies on its own).
func FormatFloat(v float64) string {
	return fmt.Sprintf("%08X", math.Float32bits(float32(v)))
}

// ParseFloat decodes eight ASCII hex nibbles into a float64. It is the
// reading side of FormatFloat, used by tests and clients that verify
// the wire.
func ParseFloat(s string) (float64, error) {
	if len(s) != 8 {
		return 0, fmt.Errorf("float field of %d characters, want 8", len(s))
	}
	var bits uint32
	for i := 0; i < 8; i++ {
		d, ok := hexDigit(rune(s[i]))
		if !ok {
			return 0, fmt.Errorf("float field %q carries a non hex digit", s)
		}
		bits = bits<<4 | uint32(d)
	}
	return float64(math.Float32frombits(bits)), nil
}

func hexDigit(c rune) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	}
	return 0, false
}

// dateLayout is the packed date and time: two digits each for year,
// month, day, hour and minute.
const dateLayout = "0601021504"

// FormatDate renders the packed YYMMDDHHmm date and time.
func FormatDate(t time.Time) string { return t.Format(dateLayout) }

// FormatStatusBits renders the 16 tank status bits as four hex digits,
// bit 1 (the least significant) first: delivery in progress, leak test
// in progress, invalid fuel height, the rest unused.
func FormatStatusBits(bits uint16) string {
	return fmt.Sprintf("%04X", bits)
}

// lineTail closes every display format line: carriage return, line
// feed and six null characters.
const lineTail = "\r\n\x00\x00\x00\x00\x00\x00"

// buildDisplay renders the body of a display format response: every
// line ends with the line tail and the message starts and ends with a
// blank line. BuildDisplayResponse wraps the result in SOH, the echoed
// function code and ETX.
func buildDisplay(lines []string) []byte {
	var out []byte
	emit := func(line string) {
		out = append(out, line...)
		out = append(out, lineTail...)
	}
	emit("")
	for _, l := range lines {
		emit(l)
	}
	emit("")
	return out
}
