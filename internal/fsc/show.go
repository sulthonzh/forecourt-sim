// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The SHOW command readouts. SHOW works at the normal prompt; only
// the computer format transaction retrieval needs the privileged
// prompt. The readouts draw on the station document, the core stock,
// capacity and totals and the controller transaction buffer; the
// values that have no core source (pulses per unit, sentry state,
// timers, pump activity) are fixed documented conventions.

// show routes one SHOW command line with the SHOW or SH verb already
// stripped.
func (c *Controller) show(s *Session, rest string) []byte {
	up := strings.ToUpper(strings.TrimSpace(rest))
	switch up {
	case "SYSTEM":
		return c.showSystem(s)
	case "TANK":
		return c.showTank(s)
	case "NETWORK":
		return c.showNetwork(s)
	case "IP":
		return c.showIP(s)
	}
	if strings.HasPrefix(up, "PUMP ") {
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(up, "PUMP ")))
		if err != nil || n < 1 {
			c.notify("unknown_command")
			return []byte("UNKNOWN COMMAND\r\n" + s.prompt())
		}
		return c.showPump(s, n)
	}
	q, err := parseCFQuery(rest)
	if err != nil {
		c.notify("unknown_command")
		return []byte("UNKNOWN COMMAND\r\n" + s.prompt())
	}
	if q.cfFormat {
		if !s.atPriv() {
			return []byte("PRIVILEGED ACCESS REQUIRED\r\n" + s.prompt())
		}
		return s.startCF(newCFStream(cfHeader(), c.cfRecords(q)))
	}
	if q.single {
		return c.showTransaction(s, q.transID)
	}
	return c.showTxnList(s, q.conds)
}

// answerLines joins the CRLF terminated lines and appends the prompt.
func answerLines(s *Session, lines []string) []byte {
	return []byte(strings.Join(lines, "\r\n") + "\r\n" + s.prompt())
}

// showSystem answers the system readout: the simulator version, the
// virtual clock stamp with the fixed System ON state, the enabled
// networks (none until SET NETWORK configures a host), the installed
// PCT positions and the tanks below their low level.
func (c *Controller) showSystem(s *Session) []byte {
	networks := "NONE"
	if c.hostIP != "" {
		networks = "HOST"
	}
	positions := make([]string, len(c.doc.FuellingPoints))
	for i := range positions {
		positions[i] = strconv.Itoa(i + 1)
	}
	low := []string{}
	for n := 1; n <= len(c.doc.Tanks); n++ {
		if row := c.tanks[n]; row.quantity < row.low {
			low = append(low, strconv.Itoa(n))
		}
	}
	lowTxt := "NONE"
	if len(low) > 0 {
		lowTxt = strings.Join(low, ", ")
	}
	return answerLines(s, []string{
		"FSC3000 SIMULATOR VERSION 1.0",
		strings.ToUpper(c.clk.Now().Format("Jan 02,2006 03:04 PM")) + " System ON",
		"ENABLED NETWORK(S): " + networks,
		"INSTALLED PCT(S): PCT 1, POSITIONS: " + strings.Join(positions, ", "),
		"LOW TANKS: " + lowTxt,
	})
}

// showTank answers one line per tank: product, quantity, capacity
// and low level. Quantity and low level come from the controller
// tank table (the SET TANK surface); capacity comes from the core.
func (c *Controller) showTank(s *Session) []byte {
	lines := []string{}
	for n := 1; n <= len(c.doc.Tanks); n++ {
		tank := c.doc.Tanks[n-1]
		row := c.tanks[n]
		lines = append(lines, fmt.Sprintf("TANK #%d %s QUANTITY: %s CAPACITY: %s LOW LEVEL: %s",
			n, c.productName(tank.ProductID),
			litres1(int64(row.quantity)), litres1(int64(c.core.Capacity(tank.ID))), litres1(int64(row.low))))
	}
	if len(lines) == 0 {
		lines = append(lines, "NO TANKS CONFIGURED")
	}
	return answerLines(s, lines)
}

// showPump answers the pump position readout. The pulses per unit,
// the sentry state, the timeouts, the max fuel and the pump activity
// are the fixed documented conventions; the totals come from the
// core.
func (c *Controller) showPump(s *Session, n int) []byte {
	fp, ok := c.fuellingPointAt(n)
	if !ok || len(fp.Nozzles) == 0 {
		return answerLines(s, []string{fmt.Sprintf("PUMP %d NOT CONFIGURED", n)})
	}
	nozzle := fp.Nozzles[0]
	totals := c.core.Totals(nozzle.ID)
	fuel := c.fuelTypeOf(fp.ID)
	return answerLines(s, []string{
		fmt.Sprintf("PCT 1 POSITION %d PUMP #%d", n, n),
		fmt.Sprintf("FUEL TYPE CODE %d: %s", fuel, c.productName(nozzle.ProductID)),
		fmt.Sprintf("TANK#: %d", c.tankNumberOf(c.core.TankOf(nozzle.ID))),
		"PULSES PER LITRE: 100",
		fmt.Sprintf("ABSOLUTE MAX QUANTITY: %d LITRE", c.maxFuelL(n)),
		"PUMP INACTIVE",
		"TOTALS: " + litres1(int64(totals.VolumeTotalML)),
		"TOTALIZER: " + litres1(int64(totals.VolumeTotalML)) + " LITRE",
		"PUMP SENTRY: DISABLED",
		"***PUMP TIMEOUTS***",
		"TOTAL FUELING TIMEOUT (MIN): 5",
		"PUMP HANDLE TIME-OUT (SEC): 60",
		"FIRST PULSE TIME-OUT (SEC): 60",
		"MISSING PULSE TIME-OUT (SEC): 30",
	})
}

// showTransaction answers the long display form of one buffered
// transaction.
func (c *Controller) showTransaction(s *Session, id int64) []byte {
	for seq, t := range c.buffered() {
		if t.TransactionID != id {
			continue
		}
		ts := txnStamp(t)
		return answerLines(s, []string{
			fmt.Sprintf("SEQUENCE #: %d", seq+1),
			fmt.Sprintf("TRANSACTION #: %d", t.TransactionID),
			"REASON FOR TERMINATION: " + termWord(termOf(t)),
			"DATE: " + stampDate(ts),
			"TIME: " + stampTime(ts),
			"FUELTYPE: " + c.productName(c.productOfFP(t.FuellingPoint)),
			fmt.Sprintf("PUMP#: %d", c.pumpNumber(t.FuellingPoint)),
			"QUANTITY: " + litres3(int64(t.VolumeML)),
			fmt.Sprintf("PRICE PER LITRE: %d", t.UnitPriceMinor),
			fmt.Sprintf("TOTAL: %d", t.AmountMinor),
			"RECEIPT: NOT ISSUED",
		})
	}
	return answerLines(s, []string{fmt.Sprintf("TRANSACTION %d NOT FOUND", id)})
}

// showTxnList answers one summary line per buffered transaction that
// matches the conditions, in buffer order.
func (c *Controller) showTxnList(s *Session, conds []cfCond) []byte {
	txns := c.matched(conds)
	if len(txns) == 0 {
		return answerLines(s, []string{"NO TRANSACTIONS"})
	}
	lines := []string{fmt.Sprintf("TRANSACTIONS: %d", len(txns))}
	for seq, t := range txns {
		lines = append(lines, fmt.Sprintf("SEQUENCE %d TRANSACTION %d PUMP %d TERMINATION %s",
			seq+1, t.TransactionID, c.pumpNumber(t.FuellingPoint), termOf(t)))
	}
	return answerLines(s, lines)
}

// showNetwork answers the FSC owned host configuration: the primary
// host address and port set by SET NETWORK and the documented
// timeout defaults. No host is simulated, so sending stays off.
func (c *Controller) showNetwork(s *Session) []byte {
	ipTxt := "NOT CONFIGURED"
	if c.hostIP != "" {
		ipTxt = c.hostIP
	}
	portTxt := "NOT CONFIGURED"
	if c.hostPort > 0 {
		portTxt = strconv.Itoa(c.hostPort)
	}
	return answerLines(s, []string{
		"PRIMARY HOST IP ADDRESS: " + ipTxt,
		"PRIMARY HOST PORT: " + portTxt,
		fmt.Sprintf("HOST AUTHORIZATION TIMEOUT (SECS): %d", c.hostTimeout),
		fmt.Sprintf("MAX QUANTITY IF HOST DOWN AUTHS ALLOWED: %d", c.hostMQF),
		"SEND TRANSACTIONS TO HOST: NO",
	})
}

// showIP answers the FSC owned LAN port configuration: the DHCP
// switch and the port (10001 under DHCP, per the documented
// default), plus the static address when DHCP is off.
func (c *Controller) showIP(s *Session) []byte {
	dhcpTxt := "OFF"
	if c.dhcp {
		dhcpTxt = "ON"
		return answerLines(s, []string{
			"DHCP: " + dhcpTxt,
			fmt.Sprintf("CA IP PORT: %d", c.ipPort),
		})
	}
	return answerLines(s, []string{
		"DHCP: " + dhcpTxt,
		"CA IP STATIC ADDRESS: " + c.ipAddr,
		fmt.Sprintf("CA IP PORT: %d", c.ipPort),
	})
}

// buffered returns the buffered transactions in arrival order.
func (c *Controller) buffered() []contract.Transaction {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]contract.Transaction, 0, len(c.order))
	for _, id := range c.order {
		out = append(out, c.txns[id])
	}
	return out
}

// matched filters the buffered transactions by the query conditions.
func (c *Controller) matched(conds []cfCond) []contract.Transaction {
	out := []contract.Transaction{}
	for _, t := range c.buffered() {
		if matchTxn(t, conds) {
			out = append(out, t)
		}
	}
	return out
}

// cfRecords renders every buffered transaction the query names as a
// paced record, in buffer order: the WHERE conditions filter, and a
// numeric transaction number narrows the stream to that record. The
// transmission sequence numbers run over the rendered records.
func (c *Controller) cfRecords(q *cfQuery) []string {
	filtered := []contract.Transaction{}
	for _, t := range c.buffered() {
		if q.single && t.TransactionID != q.transID {
			continue
		}
		if !matchTxn(t, q.conds) {
			continue
		}
		filtered = append(filtered, t)
	}
	out := []string{}
	for seq, t := range filtered {
		out = append(out, cfRecord(int64(seq+1), termOf(t), t, c.fuelTypeOf(t.FuellingPoint), c.pumpNumber(t.FuellingPoint)))
	}
	return out
}

// termOf picks the termination code of one buffered transaction: the
// manager pump-on user marks its sale Z, every other granted sale is
// the normal termination.
func termOf(t contract.Transaction) string {
	if t.UserID == pumpOnUser {
		return termManager
	}
	return termNormal
}

// termWord is the display word of a termination code.
func termWord(term string) string {
	if term == termManager {
		return "MANAGER"
	}
	return "NORMAL"
}

// fuellingPointAt returns the fuelling point at a one based pump
// position, the wire pump number.
func (c *Controller) fuellingPointAt(n int) (contract.FuellingPoint, bool) {
	if n < 1 || n > len(c.doc.FuellingPoints) {
		return contract.FuellingPoint{}, false
	}
	return c.doc.FuellingPoints[n-1], true
}

// pumpNumber is the wire pump number of a fuelling point: its
// position in the station document, one based.
func (c *Controller) pumpNumber(fpID string) int {
	for i, fp := range c.doc.FuellingPoints {
		if fp.ID == fpID {
			return i + 1
		}
	}
	return 0
}

// fuelTypeOf is the fuel type code of a fuelling point: the product
// position of its first nozzle, one based.
func (c *Controller) fuelTypeOf(fpID string) int {
	for _, fp := range c.doc.FuellingPoints {
		if fp.ID != fpID || len(fp.Nozzles) == 0 {
			continue
		}
		return c.productPosition(fp.Nozzles[0].ProductID)
	}
	return 0
}

// productOfFP is the product id of a fuelling point's first nozzle.
func (c *Controller) productOfFP(fpID string) string {
	for _, fp := range c.doc.FuellingPoints {
		if fp.ID == fpID && len(fp.Nozzles) > 0 {
			return fp.Nozzles[0].ProductID
		}
	}
	return ""
}

// productPosition is the one based position of a product in the
// station document.
func (c *Controller) productPosition(productID string) int {
	for i, p := range c.doc.Products {
		if p.ID == productID {
			return i + 1
		}
	}
	return 0
}

// productName is the upper case product name of a product id.
func (c *Controller) productName(productID string) string {
	for _, p := range c.doc.Products {
		if p.ID == productID {
			return strings.ToUpper(p.Name)
		}
	}
	return strings.ToUpper(productID)
}

// tankNumberOf maps a tank id to its one based tank number.
func (c *Controller) tankNumberOf(tankID string) int {
	for i, t := range c.doc.Tanks {
		if t.ID == tankID {
			return i + 1
		}
	}
	return 0
}

// litres1 renders milli-litres as units with one decimal digit by
// integer math only.
func litres1(ml int64) string {
	if ml < 0 {
		ml = 0
	}
	return fmt.Sprintf("%d.%d", ml/1000, (ml%1000)/100)
}

// litres3 renders milli-litres as units with three decimal digits by
// integer math only.
func litres3(ml int64) string {
	if ml < 0 {
		ml = 0
	}
	return fmt.Sprintf("%d.%03d", ml/1000, ml%1000)
}

// stampDate renders a transaction stamp as MMM DD,YYYY.
func stampDate(t time.Time) string {
	return strings.ToUpper(t.Format("Jan 02,2006"))
}

// stampTime renders a transaction stamp as hh:mm AM/PM.
func stampTime(t time.Time) string {
	return t.Format("03:04 PM")
}
