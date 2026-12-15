// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"fmt"
	"strconv"
	"strings"
)

// defaultSerialSecurity is the HLD console's documented default code.
const defaultSerialSecurity = "000000"

// handleHLD answers on the tls-hld profile: a small command set in
// the HLD text layout (SOH, CRLF, the echoed upper case code, CRLF,
// the report lines, CRLF, ETX; no checksum). The serial security
// switch, when armed, requires the correct six digit code on every
// request: a wrong or missing code is answered with silence. Unknown
// codes and unknown tank selectors answer the bare 9999 error frame.
func (g *Gauge) handleHLD(code, security, data string) []byte {
	upper := strings.ToUpper(code)
	if upper == "S50400" {
		// S50400 carries its old code in the data field and checks
		// it there, so it does not pass the generic security gate.
		return g.hldSecurityChange(data)
	}
	if g.serialSecurityOn && security != g.serialSecurity {
		return nil
	}
	if len(upper) == 6 {
		if selector, err := strconv.Atoi(upper[4:6]); err == nil {
			switch upper[:4] {
			case "I201":
				return g.hldInventory(upper, selector)
			case "I205":
				return g.hldStatus(upper, selector)
			}
		}
	}
	g.notify("unknown_code")
	return BuildHLDErrorResponse()
}

// hldInventory answers the I201TT in-tank inventory report: the
// TANK, HEIGHT, WATER and TEMP columns, one row per tank.
func (g *Gauge) hldInventory(code string, selector int) []byte {
	lines := []string{"TANK    HEIGHT    WATER    TEMP"}
	rows := 0
	for _, t := range g.doc.Tanks {
		no := g.tankNo(t.ID)
		if selector != 0 && no != selector {
			continue
		}
		vol := float64(g.core.Stock(t.ID))
		lines = append(lines, fmt.Sprintf("%3d      %.1f      %.1f     %.2f",
			no, g.heightOf(t, vol), 0.0, productTemp))
		rows++
	}
	if rows == 0 {
		return BuildHLDErrorResponse()
	}
	return buildHLDResponse(code, lines)
}

// hldStatus answers the I205TT in-tank status report: the TANK and
// STATUS columns. Every simulated tank reports ALL FUNCTIONS NORMAL;
// a station without tanks reports the single line the console
// documents for that case.
func (g *Gauge) hldStatus(code string, selector int) []byte {
	if len(g.doc.Tanks) == 0 {
		return buildHLDResponse(code, []string{"NO TANKS CONFIGURED"})
	}
	lines := []string{"TANK    STATUS"}
	rows := 0
	for _, t := range g.doc.Tanks {
		no := g.tankNo(t.ID)
		if selector != 0 && no != selector {
			continue
		}
		lines = append(lines, fmt.Sprintf("%3d     ALL FUNCTIONS NORMAL", no))
		rows++
	}
	if rows == 0 {
		return BuildHLDErrorResponse()
	}
	return buildHLDResponse(code, lines)
}

// hldSecurityChange answers S50400, the serial security code change.
// With the switch armed the request carries the old and the new code
// and the old one must match, or the console stays silent. With the
// switch open the request carries the new code alone. The answer
// echoes the Inquire-style code I50400 and the new code.
func (g *Gauge) hldSecurityChange(data string) []byte {
	if g.serialSecurityOn {
		if len(data) != 2*lenSecurity || data[:lenSecurity] != g.serialSecurity {
			return nil
		}
		data = data[lenSecurity:]
	}
	if len(data) != lenSecurity {
		return BuildHLDErrorResponse()
	}
	for _, c := range data {
		if c < '0' || c > '9' {
			return BuildHLDErrorResponse()
		}
	}
	g.serialSecurity = data
	return buildHLDResponse("I50400", []string{data})
}

// buildHLDResponse assembles the HLD frame: SOH, CRLF, the echoed
// code, CRLF, one CRLF between the lines, a final CRLF, ETX.
func buildHLDResponse(code string, lines []string) []byte {
	out := []byte{SOH, '\r', '\n'}
	out = append(out, code...)
	for _, l := range lines {
		out = append(out, '\r', '\n')
		out = append(out, l...)
	}
	return append(out, '\r', '\n', ETX)
}

// BuildHLDErrorResponse is the HLD console's answer to an
// unrecognized request: the bare 9999 frame, no checksum.
func BuildHLDErrorResponse() []byte {
	return []byte{SOH, '9', '9', '9', '9', ETX}
}
