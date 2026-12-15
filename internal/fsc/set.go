// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"strconv"
	"strings"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The SET and CONFIGURE commands. Every command writes the FSC owned
// configuration only: the controller tank table, the host and LAN
// port values, the password gates and the position max fuel. The
// station core is never written (the ledger stays the stock truth and
// the control plane owns the station state), so the configuration is
// in memory per boot and outside the snapshot. Each command answers
// one simulator worded line plus the prompt; a refused command is one
// line too.

// set routes one SET command line with the SET verb already stripped.
func (c *Controller) set(s *Session, rest string) []byte {
	up := strings.ToUpper(strings.TrimSpace(rest))
	fields := strings.Fields(up)
	if len(fields) == 0 {
		return refused(s)
	}
	switch fields[0] {
	case "TANK":
		return c.setTank(s, fields[1:])
	case "PUMP":
		return c.setPump(s, fields[1:])
	case "NETWORK", "HOST":
		return c.setNetwork(s, fields[1:])
	case "IP":
		return c.setIP(s, fields[1:])
	case "PASSWORD":
		// the password values keep the case of the typed line: the
		// gates compare case sensitively, so the arguments split
		// from the raw line, not the upper-cased one
		return c.setPassword(s, strings.Fields(strings.TrimSpace(rest))[1:])
	}
	return refused(s)
}

// refused answers the one line refusal with the prompt.
func refused(s *Session) []byte {
	return []byte("INVALID VALUES\r\n" + s.prompt())
}

// maxFuelL is the configured max fuel of one position in litres.
func (c *Controller) maxFuelL(n int) int {
	if v, ok := c.posMaxFuel[n]; ok {
		return v
	}
	return defaultMaxFuelL
}

// setTank writes one controller tank table row with the documented
// dialogue fields in their order: the fuel type code (1 to 32), the
// current inventory level and the low level alarm point, both as
// integer milli-litres like every volume the simulator carries. The
// core stock is never touched.
func (c *Controller) setTank(s *Session, args []string) []byte {
	if len(args) != 4 {
		return refused(s)
	}
	qty, ok3 := atoiIn(args[2], 0, maxSetUnits)
	low, ok4 := atoiIn(args[3], 0, maxSetUnits)
	fuel, ok2 := atoiIn(args[1], 1, 32)
	if !ok2 || !ok3 || !ok4 {
		return refused(s)
	}
	n, ok := atoiIn(args[0], 1, len(c.doc.Tanks))
	if !ok {
		if !isDigits(args[0]) {
			return refused(s)
		}
		bad, _ := strconv.Atoi(args[0])
		return []byte("TANK " + strconv.Itoa(bad) + " NOT CONFIGURED\r\n" + s.prompt())
	}
	c.mu.Lock()
	c.tanks[n] = tankRow{fuelType: fuel, quantity: contract.VolumeML(qty), low: contract.VolumeML(low)}
	c.mu.Unlock()
	return []byte("TANK " + strconv.Itoa(n) + " CONFIGURED\r\n" + s.prompt())
}

// setPump authorises the fuelling point at the position: the same
// route the control plane action runs, with a volume preset equal to
// the position max fuel and the manager user whose sale carries the
// manager termination code.
func (c *Controller) setPump(s *Session, args []string) []byte {
	if len(args) != 2 || args[0] != "ON" {
		return refused(s)
	}
	n, ok := atoiIn(args[1], 1, len(c.doc.FuellingPoints))
	if !ok {
		if !isDigits(args[1]) {
			return refused(s)
		}
		m, _ := strconv.Atoi(args[1])
		return []byte("PUMP " + strconv.Itoa(m) + " NOT CONFIGURED\r\n" + s.prompt())
	}
	if c.o.Authorise == nil {
		return []byte("PUMP " + strconv.Itoa(n) + " REFUSED\r\n" + s.prompt())
	}
	maxML := contract.VolumeML(c.maxFuelL(n)) * 1000
	preset := contract.Preset{Kind: "volume", VolumeML: &maxML}
	if err := c.o.Authorise(c.doc.FuellingPoints[n-1].ID, preset, pumpOnUser); err != nil {
		return []byte("PUMP " + strconv.Itoa(n) + " REFUSED\r\n" + s.prompt())
	}
	return []byte("PUMP " + strconv.Itoa(n) + " ON\r\n" + s.prompt())
}

// setNetwork writes the primary host address and port (the SET HOST
// alias lands here too); the authorization timeout and the max
// quantity keep their documented defaults of 15 seconds and 500.
func (c *Controller) setNetwork(s *Session, args []string) []byte {
	if len(args) != 2 || !validIP(args[0]) {
		return refused(s)
	}
	port, ok := atoiIn(args[1], 1, 65535)
	if !ok {
		return refused(s)
	}
	c.mu.Lock()
	c.hostIP = args[0]
	c.hostPort = port
	c.mu.Unlock()
	return []byte("NETWORK CONFIGURED\r\n" + s.prompt())
}

// setIP switches the LAN port configuration: the bare form restores
// the documented DHCP default with port 10001, the address and port
// form disables DHCP for a static address.
func (c *Controller) setIP(s *Session, args []string) []byte {
	if len(args) == 0 {
		c.mu.Lock()
		c.dhcp = true
		c.ipAddr = ""
		c.ipPort = 10001
		c.mu.Unlock()
		return []byte("DHCP ENABLED\r\nCA IP PORT: 10001\r\n" + s.prompt())
	}
	if len(args) != 2 || !validIP(args[0]) {
		return refused(s)
	}
	port, ok := atoiIn(args[1], 1, 65535)
	if !ok {
		return refused(s)
	}
	c.mu.Lock()
	c.dhcp = false
	c.ipAddr = args[0]
	c.ipPort = port
	c.mu.Unlock()
	return []byte("DHCP DISABLED\r\nCA IP STATIC ADDRESS: " + args[0] +
		"\r\nCA IP PORT: " + strconv.Itoa(port) + "\r\n" + s.prompt())
}

// setPassword rewrites the password gates: one value changes the main
// gate, the second value changes the remote gate. The comparison
// stays case sensitive.
func (c *Controller) setPassword(s *Session, args []string) []byte {
	if len(args) == 0 || len(args) > 2 {
		return refused(s)
	}
	c.mu.Lock()
	c.o.MainPassword = args[0]
	if len(args) == 2 {
		c.o.RemotePassword = args[1]
	}
	c.mu.Unlock()
	return []byte("PASSWORDS CHANGED\r\n" + s.prompt())
}

// configure routes one CONFIGURE command line with the CONFIGURE verb
// already stripped: CONFIGURE PCT 1 POS n writes the FSC owned
// position values. The simulator installs a single PCT.
func (c *Controller) configure(s *Session, rest string) []byte {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(rest)))
	if len(fields) == 5 && fields[0] == "PCT" && fields[2] == "POS" {
		pct, okPct := atoiIn(fields[1], 1, 1)
		pos, okPos := atoiIn(fields[3], 1, len(c.doc.FuellingPoints))
		maxL, okMax := atoiIn(fields[4], 1, maxSetUnits)
		if okPct && okPos && okMax {
			c.mu.Lock()
			c.posMaxFuel[pos] = maxL
			c.mu.Unlock()
			return []byte("PCT " + strconv.Itoa(pct) + " POSITION " + strconv.Itoa(pos) +
				" CONFIGURED\r\n" + s.prompt())
		}
		return refused(s)
	}
	return refused(s)
}

// maxSetUnits bounds the whole unit values the dialogue fields take:
// the litres a tank row or a max fuel can carry.
const maxSetUnits = 1 << 30

// atoiIn parses a decimal string and keeps it inside [lo, hi].
func atoiIn(s string, lo, hi int) (int, bool) {
	if !isDigits(s) {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < lo || v > hi {
		return 0, false
	}
	return v, true
}

// validIP checks the documented dotted quad address format.
func validIP(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if len(p) > 3 {
			return false
		}
		if _, ok := atoiIn(p, 0, 255); !ok {
			return false
		}
	}
	return true
}
