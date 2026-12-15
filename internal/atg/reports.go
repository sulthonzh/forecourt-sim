// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The gauge derives its alarms from the station core's tank state at
// scan time, using the same rule the core itself applies: a tank
// under ten percent of capacity is in a tank low condition. The tank
// low alarm is a warning, so the simulator classifies it as non
// priority; category 02 (tank alarm), type 05 (tank low product).
const (
	alarmCategoryTank    = 2
	alarmLowProduct      = 5
	sensorCategoryUnused = 0
	alarmStateCleared    = 1
	alarmStateOccurred   = 2
)

// gaugeAlarm is one alarm the gauge tracks.
type gaugeAlarm struct {
	tankID   string
	tankNo   int
	category int // AA, the alarm category
	typeno   int // NN, the alarm type number
	priority bool
	occurred time.Time
}

// alarmRecord is one line of the alarm history: an occurrence or a
// clear of an alarm, with its virtual timestamp.
type alarmRecord struct {
	alarm gaugeAlarm
	state int
	ts    time.Time
}

// AlarmEntry is the serializable form of one gauge alarm.
type AlarmEntry struct {
	TankID   string `json:"tank_id"`
	TankNo   int    `json:"tank_no"`
	Category int    `json:"category"`
	Typeno   int    `json:"typeno"`
	Priority bool   `json:"priority"`
	Occurred int64  `json:"occurred_unix_nanos"`
}

// AlarmEvent is the serializable form of one history line.
type AlarmEvent struct {
	Alarm AlarmEntry `json:"alarm"`
	State int        `json:"state"`
	Ts    int64      `json:"ts_unix_nanos"`
}

// AlarmSnapshot is the serializable gauge alarm state (snapshot
// support): the active alarms, the full history and the low latches.
type AlarmSnapshot struct {
	Active  map[string]AlarmEntry `json:"active"`
	History []AlarmEvent          `json:"history"`
	Latched map[string]bool       `json:"low_latched"`
}

// ExportAlarms captures the alarm state (snapshot support).
func (g *Gauge) ExportAlarms() AlarmSnapshot {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := AlarmSnapshot{
		Active:  map[string]AlarmEntry{},
		Latched: map[string]bool{},
	}
	entry := func(a gaugeAlarm) AlarmEntry {
		return AlarmEntry{
			TankID: a.tankID, TankNo: a.tankNo, Category: a.category,
			Typeno: a.typeno, Priority: a.priority,
			Occurred: a.occurred.UnixNano(),
		}
	}
	for id, a := range g.active {
		out.Active[id] = entry(a)
	}
	for _, r := range g.history {
		out.History = append(out.History, AlarmEvent{Alarm: entry(r.alarm), State: r.state, Ts: r.ts.UnixNano()})
	}
	for id, v := range g.lowLatched {
		out.Latched[id] = v
	}
	return out
}

// ImportAlarms replaces the alarm state (snapshot support); a nil
// snapshot leaves the state alone (pre-alarm snapshots).
func (g *Gauge) ImportAlarms(snap *AlarmSnapshot) {
	if snap == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	alarm := func(e AlarmEntry) gaugeAlarm {
		return gaugeAlarm{
			tankID: e.TankID, tankNo: e.TankNo, category: e.Category,
			typeno: e.Typeno, priority: e.Priority,
			occurred: time.Unix(0, e.Occurred),
		}
	}
	g.active = map[string]gaugeAlarm{}
	for id, e := range snap.Active {
		g.active[id] = alarm(e)
	}
	g.history = nil
	for _, ev := range snap.History {
		g.history = append(g.history, alarmRecord{alarm: alarm(ev.Alarm), state: ev.State, ts: time.Unix(0, ev.Ts)})
	}
	g.lowLatched = map[string]bool{}
	for id, v := range snap.Latched {
		g.lowLatched[id] = v
	}
}

// syncAlarms scans the tanks and moves the alarm state forward:
// crossing under the threshold records an occurrence, recovering
// above it records a clear. Active alarms that were reset stay off
// until the tank has recovered and dropped again.
func (g *Gauge) syncAlarms() {
	now := g.clk.Now()
	for i, t := range g.doc.Tanks {
		low := g.core.Stock(t.ID) < g.core.Capacity(t.ID)/10
		if low && !g.lowLatched[t.ID] {
			g.lowLatched[t.ID] = true
			a := gaugeAlarm{
				tankID:   t.ID,
				tankNo:   tankNumber(t.ID, i+1),
				category: alarmCategoryTank,
				typeno:   alarmLowProduct,
				priority: false, // the tank low alarm is a warning
				occurred: now,
			}
			g.active[t.ID] = a
			g.history = append(g.history, alarmRecord{alarm: a, state: alarmStateOccurred, ts: now})
		}
		if !low && g.lowLatched[t.ID] {
			g.lowLatched[t.ID] = false
			a := g.active[t.ID]
			delete(g.active, t.ID)
			g.history = append(g.history, alarmRecord{alarm: a, state: alarmStateCleared, ts: now})
		}
	}
}

// alarmReset clears every active alarm (the remote alarm reset): the
// alarms leave the active list with a clear record and stay off while
// the condition that raised them persists.
func (g *Gauge) alarmReset() {
	now := g.clk.Now()
	for _, t := range g.doc.Tanks {
		if a, ok := g.active[t.ID]; ok {
			delete(g.active, t.ID)
			g.history = append(g.history, alarmRecord{alarm: a, state: alarmStateCleared, ts: now})
		}
	}
}

// coldStart resets the gauge to its power-up state: the alarm list,
// the history and the latches are wiped, so a condition that still
// holds alarms again on the next scan. The station core is untouched
// (the gauge resets itself, not the station).
func (g *Gauge) coldStart() {
	g.active = map[string]gaugeAlarm{}
	g.history = nil
	g.lowLatched = map[string]bool{}
}

// tankNumber parses the digits at the end of a tank id ("T3" is tank
// 3); a tank id without trailing digits counts from one in document
// order.
func tankNumber(id string, fallback int) int {
	i := len(id)
	for i > 0 && id[i-1] >= '0' && id[i-1] <= '9' {
		i--
	}
	if i < len(id) {
		if n, err := strconv.Atoi(id[i:]); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// tankNo is the wire number of a tank id.
func (g *Gauge) tankNo(id string) int {
	for i, t := range g.doc.Tanks {
		if t.ID == id {
			return tankNumber(id, i+1)
		}
	}
	return tankNumber(id, 1)
}

// productCode assigns each product a single printable character in
// document order: the first product is A, the second B, and so on.
func (g *Gauge) productCode(productID string) byte {
	if c, ok := g.productCodes[productID]; ok {
		return c
	}
	return '?'
}

// productName is the product label of one tank.
func (g *Gauge) productName(tankID string) string {
	for _, t := range g.doc.Tanks {
		if t.ID == tankID {
			for _, p := range g.doc.Products {
				if p.ID == t.ProductID {
					return p.Name
				}
			}
		}
	}
	return "?"
}

// alarmTypeName is the display name of an alarm type number.
func alarmTypeName(nn int) string {
	switch nn {
	case alarmLowProduct:
		return "LOW PRODUCT"
	}
	return "UNKNOWN"
}

// headerLines are the four 20 character station header lines: the
// station name (sanitized, truncated) followed by three blank lines.
func (g *Gauge) headerLines() []string {
	lines := []string{sanitizeHeader(g.doc.Name)}
	for i := 1; i < 4; i++ {
		lines = append(lines, strings.Repeat(" ", 20))
	}
	return lines
}

// sanitizeHeader keeps printable ASCII characters of a configured
// header line and clamps it to 20 characters.
func sanitizeHeader(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r <= 0x7E {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 20 {
		out = out[:20]
	}
	return out + strings.Repeat(" ", 20-len(out))
}

// alarmDate renders an alarm timestamp for the display format.
func alarmDate(t time.Time) string {
	return t.Format("01-02-06 15:04")
}

// systemStatusData is the packed I10100 body: the date, then one
// AANNTT group per active alarm.
func (g *Gauge) systemStatusData() string {
	s := FormatDate(g.clk.Now())
	for _, t := range g.doc.Tanks {
		if a, ok := g.active[t.ID]; ok {
			s += fmt.Sprintf("%02d%02d%02d", a.category, a.typeno, a.tankNo)
		}
	}
	return s
}

// systemStatusDisplay is the display I10100 body.
func (g *Gauge) systemStatusDisplay() []string {
	lines := append([]string{g.displayDateLine()}, g.headerLines()...)
	lines = append(lines, " SYSTEM STATUS REPORT")
	if len(g.active) == 0 {
		return append(lines, "   ALL FUNCTIONS NORMAL")
	}
	for _, t := range g.doc.Tanks {
		if a, ok := g.active[t.ID]; ok {
			lines = append(lines, g.alarmRow(a, ""))
		}
	}
	return lines
}

// alarmRow renders one display alarm row (with or without a status
// column payload); the description column carries the product label.
func (g *Gauge) alarmRow(a gaugeAlarm, status string) string {
	row := fmt.Sprintf(" T %d %-20s %-14s", a.tankNo, g.productName(a.tankID), alarmTypeName(a.typeno))
	if status != "" {
		row += fmt.Sprintf(" %-6s", status)
	}
	return row + " " + alarmDate(a.occurred)
}

// systemIDData is the packed I10300 body: the date followed by the
// four 20 character header lines.
func (g *Gauge) systemIDData() string {
	return FormatDate(g.clk.Now()) + strings.Join(g.headerLines(), "")
}

// systemIDDisplay is the display I10300 body: the date line and the
// four header lines.
func (g *Gauge) systemIDDisplay() []string {
	return append([]string{g.displayDateLine()}, g.headerLines()...)
}

// alarmHistoryData is the packed I11100/I11200 body: the date, then
// one AAccNNTTSSYYMMDDHHmm group per history record of the requested
// priority, in the order the states happened.
func (g *Gauge) alarmHistoryData(priority bool) string {
	s := FormatDate(g.clk.Now())
	for _, r := range g.history {
		if r.alarm.priority != priority {
			continue
		}
		s += fmt.Sprintf("%02d%02d%02d%02d%02d", r.alarm.category, sensorCategoryUnused,
			r.alarm.typeno, r.alarm.tankNo, r.state) + FormatDate(r.ts)
	}
	return s
}

// alarmHistoryDisplay is the display body of a priority or non
// priority alarm history report.
func (g *Gauge) alarmHistoryDisplay(title string, priority bool) []string {
	lines := append([]string{g.displayDateLine()}, g.headerLines()...)
	lines = append(lines, " "+title,
		" ID DESCRIPTION                 ALARM TYPE     STATUS DATE    TIME")
	for _, r := range g.history {
		if r.alarm.priority != priority {
			continue
		}
		state := "ALARM"
		if r.state == alarmStateCleared {
			state = "CLEAR"
		}
		lines = append(lines, fmt.Sprintf(" T %d %-20s %-14s %-6s %s",
			r.alarm.tankNo, g.productName(r.alarm.tankID), alarmTypeName(r.alarm.typeno), state, alarmDate(r.ts)))
	}
	return lines
}

// activeAlarmsData is the packed I11300 body: the date, the 80 header
// characters, then one AAccNNTTYYMMDDHHmm group per active alarm.
func (g *Gauge) activeAlarmsData() string {
	s := FormatDate(g.clk.Now()) + strings.Join(g.headerLines(), "")
	for _, t := range g.doc.Tanks {
		if a, ok := g.active[t.ID]; ok {
			s += fmt.Sprintf("%02d%02d%02d%02d", a.category, sensorCategoryUnused,
				a.typeno, a.tankNo) + FormatDate(a.occurred)
		}
	}
	return s
}

// activeAlarmsDisplay is the display I11300 body.
func (g *Gauge) activeAlarmsDisplay() []string {
	lines := append([]string{g.displayDateLine()}, g.headerLines()...)
	lines = append(lines, " ACTIVE ALARM STATUS",
		" ID DESCRIPTION                 ALARM TYPE           DATE     TIME")
	for _, t := range g.doc.Tanks {
		if a, ok := g.active[t.ID]; ok {
			lines = append(lines, g.alarmRow(a, ""))
		}
	}
	return lines
}

// clearedAlarmsData is the packed I11400 body: the date, the 80
// header characters, then one AAccNNTTSSYYMMDDHHmm group per cleared
// alarm record.
func (g *Gauge) clearedAlarmsData() string {
	s := FormatDate(g.clk.Now()) + strings.Join(g.headerLines(), "")
	for _, r := range g.history {
		if r.state != alarmStateCleared {
			continue
		}
		s += fmt.Sprintf("%02d%02d%02d%02d%02d", r.alarm.category, sensorCategoryUnused,
			r.alarm.typeno, r.alarm.tankNo, r.state) + FormatDate(r.ts)
	}
	return s
}

// clearedAlarmsDisplay is the display I11400 body.
func (g *Gauge) clearedAlarmsDisplay() []string {
	lines := append([]string{g.displayDateLine()}, g.headerLines()...)
	lines = append(lines, " CLEARED ALARMS REPORT",
		" ID DESCRIPTION                 ALARM TYPE     STATUS DATE    TIME")
	for _, r := range g.history {
		if r.state != alarmStateCleared {
			continue
		}
		lines = append(lines, fmt.Sprintf(" T %d %-20s %-14s %-6s %s",
			r.alarm.tankNo, g.productName(r.alarm.tankID), alarmTypeName(r.alarm.typeno), "CLEAR", alarmDate(r.ts)))
	}
	return lines
}

// The tank probe model: a linear stick over a full scale of 300
// (centimetres at full capacity), a water free tank at a fixed 25
// degree product temperature, and no temperature compensation, so the
// TC volume mirrors the volume. Volumes travel in the station's
// milli-litre units. Mass and density are not modelled (zero fields).
const (
	probeFullScale = 300.0
	productTemp    = 25.0
)

// tankFloats is the seven field probe reading of one tank: volume, TC
// volume, ullage, height, water, temperature, water volume.
func (g *Gauge) tankFloats(t contract.Tank) string {
	vol := float64(g.core.Stock(t.ID))
	cap := float64(g.core.Capacity(t.ID))
	height := probeFullScale * vol / cap
	var b strings.Builder
	b.WriteString(FormatFloat(vol))
	b.WriteString(FormatFloat(vol)) // TC volume mirrors the volume
	b.WriteString(FormatFloat(cap - vol))
	b.WriteString(FormatFloat(height))
	b.WriteString(FormatFloat(0)) // water
	b.WriteString(FormatFloat(productTemp))
	b.WriteString(FormatFloat(0)) // water volume
	return b.String()
}

// tankRecord is one packed I201 record: TT, the product code, the
// status bits, the field count and the probe floats. The selector is
// the wire tank number the caller selected: a record for a known tank
// re-derives the number from the tank itself (the selector equals it
// by construction), a record for a tank the console does not know is
// filled with question marks and prints the selector verbatim.
func (g *Gauge) tankRecord(selector int, t contract.Tank, known bool) string {
	if !known {
		return fmt.Sprintf("%02d?", selector) + "????07" + strings.Repeat("????????", 7)
	}
	rec := fmt.Sprintf("%02d%c", g.tankNo(t.ID), g.productCode(t.ProductID))
	rec += FormatStatusBits(0) // delivery and leak test in progress are not modelled
	rec += "07"
	return rec + g.tankFloats(t)
}

// tankKnown reports whether a wire tank number belongs to a
// configured tank.
func (g *Gauge) tankKnown(no int) bool {
	for _, t := range g.doc.Tanks {
		if g.tankNo(t.ID) == no {
			return true
		}
	}
	return false
}

// inventoryData is the packed I201 body: the date, then one record
// per selected tank (00 selects all of them).
func (g *Gauge) inventoryData(selector int) string {
	s := FormatDate(g.clk.Now())
	for _, t := range g.doc.Tanks {
		if selector != 0 && g.tankNo(t.ID) != selector {
			continue
		}
		s += g.tankRecord(selector, t, true)
	}
	if selector != 0 && !g.tankKnown(selector) {
		s += g.tankRecord(selector, contract.Tank{}, false)
	}
	return s
}

// fullRecord is one packed I231 record: the I201 fields plus the full
// volume, net volume, TC net volume, mass, density and TC density.
func (g *Gauge) fullRecord(no int, t contract.Tank, known bool) string {
	if !known {
		return fmt.Sprintf("%02d?", no) + "????0D" + strings.Repeat("????????", 13)
	}
	vol := float64(g.core.Stock(t.ID))
	cap := float64(g.core.Capacity(t.ID))
	rec := fmt.Sprintf("%02d%c", g.tankNo(t.ID), g.productCode(t.ProductID))
	rec += FormatStatusBits(0)
	rec += "0D"
	rec += g.tankFloats(t)
	rec += FormatFloat(cap) // full volume
	rec += FormatFloat(vol) // net volume mirrors the volume (no water)
	rec += FormatFloat(vol) // TC net volume
	rec += FormatFloat(0)   // mass
	rec += FormatFloat(0)   // density
	rec += FormatFloat(0)   // TC density
	return rec
}

// fullInventoryData is the packed I231 body.
func (g *Gauge) fullInventoryData(selector int) string {
	s := FormatDate(g.clk.Now())
	for _, t := range g.doc.Tanks {
		if selector != 0 && g.tankNo(t.ID) != selector {
			continue
		}
		s += g.fullRecord(selector, t, true)
	}
	if selector != 0 && !g.tankKnown(selector) {
		s += g.fullRecord(selector, contract.Tank{}, false)
	}
	return s
}

// tankDelivery is one simulated delivery record of a tank. The
// balances accumulate as integer milli-litres and convert to float
// only at the wire encoding.
type tankDelivery struct {
	startVol, endVol int64
	start, end       time.Time
}

// deliveriesFor walks the ledger and reconstructs the delivery
// history of one tank: the stock before and after each delivery, from
// the opening balance and the movements the ledger records. The
// balances are integer milli-litres throughout. The simulator records
// one instant per delivery, so the start and end stamps match.
func (g *Gauge) deliveriesFor(tankID string) []tankDelivery {
	balance := int64(0)
	var out []tankDelivery
	for _, rec := range g.core.Ledger() {
		if rec.Tank != tankID {
			continue
		}
		switch rec.Kind {
		case "opening":
			balance += int64(rec.VolumeML)
		case "delivery":
			ts := parseLedgerTs(rec.Ts, g.clk.Epoch())
			out = append(out, tankDelivery{
				startVol: balance,
				endVol:   balance + int64(rec.VolumeML),
				start:    ts,
				end:      ts,
			})
			balance += int64(rec.VolumeML)
		case "sale":
			balance -= int64(rec.VolumeML)
		}
	}
	return out
}

// parseLedgerTs reads a ledger timestamp; a record without a stamp
// falls back to the clock epoch.
func parseLedgerTs(s string, epoch time.Time) time.Time {
	if t, err := time.Parse(contract.TsLayout, s); err == nil {
		return t
	}
	return epoch
}

// heightOf is the probe height of a volume in one tank.
func (g *Gauge) heightOf(t contract.Tank, vol float64) float64 {
	return probeFullScale * vol / float64(g.core.Capacity(t.ID))
}

// deliveryRecord is one packed I202 record: TT, the product code, the
// delivery count, then per delivery the start and end stamps, the
// field count and ten floats (start volume, start TC, start water,
// start temp, end volume, end TC, end water, end temp, start height,
// end height).
func (g *Gauge) deliveryRecord(t contract.Tank, deliveries []tankDelivery) string {
	rec := fmt.Sprintf("%02d%c", g.tankNo(t.ID), g.productCode(t.ProductID))
	rec += fmt.Sprintf("%02d", len(deliveries))
	for _, d := range deliveries {
		rec += FormatDate(d.start) + FormatDate(d.end)
		rec += "0A"
		rec += FormatFloat(float64(d.startVol))
		rec += FormatFloat(float64(d.startVol)) // TC mirrors
		rec += FormatFloat(0)                   // starting water
		rec += FormatFloat(productTemp)
		rec += FormatFloat(float64(d.endVol))
		rec += FormatFloat(float64(d.endVol)) // TC mirrors
		rec += FormatFloat(0)                 // ending water
		rec += FormatFloat(productTemp)
		rec += FormatFloat(g.heightOf(t, float64(d.startVol)))
		rec += FormatFloat(g.heightOf(t, float64(d.endVol)))
	}
	return rec
}

// deliveryData is the packed I202 body.
func (g *Gauge) deliveryData(selector int) string {
	s := FormatDate(g.clk.Now())
	for _, t := range g.doc.Tanks {
		if selector != 0 && g.tankNo(t.ID) != selector {
			continue
		}
		s += g.deliveryRecord(t, g.deliveriesFor(t.ID))
	}
	if selector != 0 && !g.tankKnown(selector) {
		s += fmt.Sprintf("%02d?", selector) + "00"
	}
	return s
}

// shiftRecord is one packed I204 record: TT, the product code, the
// shift number, the field count and thirteen floats. The simulator
// runs shift 01 and does not model shift rollover: the starting
// values mirror the current reading and the total value is zero.
func (g *Gauge) shiftRecord(t contract.Tank) string {
	rec := fmt.Sprintf("%02d%c", g.tankNo(t.ID), g.productCode(t.ProductID))
	rec += "01" // shift number
	rec += "0D"
	vol := float64(g.core.Stock(t.ID))
	cap := float64(g.core.Capacity(t.ID))
	ullage := cap - vol
	height := probeFullScale * vol / cap
	for _, v := range []float64{
		vol, ullage, vol, height, 0, productTemp, // shift start
		vol, ullage, vol, height, 0, productTemp, // ending values
		0, // total value
	} {
		rec += FormatFloat(v)
	}
	return rec
}

// shiftData is the packed I204 body.
func (g *Gauge) shiftData(selector int) string {
	s := FormatDate(g.clk.Now())
	for _, t := range g.doc.Tanks {
		if selector != 0 && g.tankNo(t.ID) != selector {
			continue
		}
		s += g.shiftRecord(t)
	}
	return s
}

// tankStatusData is the packed I205 body: per tank the active alarm
// count in hex followed by the alarm type numbers.
func (g *Gauge) tankStatusData(selector int) string {
	s := FormatDate(g.clk.Now())
	for _, t := range g.doc.Tanks {
		if selector != 0 && g.tankNo(t.ID) != selector {
			continue
		}
		s += fmt.Sprintf("%02d", g.tankNo(t.ID))
		var types []string
		if a, ok := g.active[t.ID]; ok {
			types = append(types, fmt.Sprintf("%02X", a.typeno))
		}
		s += fmt.Sprintf("%02X", len(types))
		for _, typeno := range types {
			s += typeno
		}
	}
	return s
}

// tankAlarmHistoryData is the packed I206 body: per tank the number
// of history occurrences in decimal, then per occurrence the stamp
// and the alarm type in four hex digits.
func (g *Gauge) tankAlarmHistoryData(selector int) string {
	s := FormatDate(g.clk.Now())
	for _, t := range g.doc.Tanks {
		if selector != 0 && g.tankNo(t.ID) != selector {
			continue
		}
		var occurred []alarmRecord
		for _, r := range g.history {
			if r.alarm.tankID == t.ID && r.state == alarmStateOccurred {
				occurred = append(occurred, r)
			}
		}
		s += fmt.Sprintf("%02d", g.tankNo(t.ID))
		s += fmt.Sprintf("%02d", len(occurred))
		for _, r := range occurred {
			s += FormatDate(r.ts) + fmt.Sprintf("%04X", r.alarm.typeno)
		}
	}
	return s
}

// relayStatusData is the packed I406 body: the date followed by one
// relay status pair per relay. The simulator has no relays, so the
// report carries the date only.
func (g *Gauge) relayStatusData() string {
	return FormatDate(g.clk.Now())
}

// reportHead starts a display report: the date line, the station
// headers and the title.
func (g *Gauge) reportHead(title string) []string {
	lines := append([]string{g.displayDateLine()}, g.headerLines()...)
	return append(lines, " "+title)
}

// inventoryDisplay is the display I201 body.
func (g *Gauge) inventoryDisplay() []string {
	lines := append(g.reportHead("INVENTORY REPORT"),
		" TANK PRODUCT                   VOLUME TC VOLUME   ULLAGE   HEIGHT   WATER    TEMP")
	for _, t := range g.doc.Tanks {
		vol := float64(g.core.Stock(t.ID))
		cap := float64(g.core.Capacity(t.ID))
		lines = append(lines, fmt.Sprintf(" %4d %-20s %12.0f %9.0f %8.0f %8.2f %6.2f %6.2f",
			g.tankNo(t.ID), g.productName(t.ID), vol, vol, cap-vol,
			g.heightOf(t, vol), 0.0, productTemp))
	}
	return lines
}

// deliveryDisplay is the display I202 body.
func (g *Gauge) deliveryDisplay() []string {
	lines := append(g.reportHead("DELIVERY REPORT"),
		" TANK     PRODUCT                INCREASE    DATE     TIME      VOLUME")
	for _, t := range g.doc.Tanks {
		deliveries := g.deliveriesFor(t.ID)
		if len(deliveries) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf(" TANK   %3d %-20s", g.tankNo(t.ID), g.productName(t.ID)))
		for _, d := range deliveries {
			lines = append(lines,
				fmt.Sprintf("      START: %s %12.0f", alarmDate(d.start), float64(d.startVol)),
				fmt.Sprintf("        END: %s %12.0f", alarmDate(d.end), float64(d.endVol)),
				fmt.Sprintf("     AMOUNT: %18.0f", float64(d.endVol-d.startVol)))
		}
	}
	return lines
}

// shiftDisplay is the display I204 body.
func (g *Gauge) shiftDisplay() []string {
	lines := append(g.reportHead("SHIFT REPORT"),
		" TANK PRODUCT                    VOLUME (shift 01 start and current)")
	for _, t := range g.doc.Tanks {
		vol := float64(g.core.Stock(t.ID))
		lines = append(lines, fmt.Sprintf(" %4d %-20s %12.0f",
			g.tankNo(t.ID), g.productName(t.ID), vol))
	}
	return lines
}

// tankStatusDisplay is the display I205 body.
func (g *Gauge) tankStatusDisplay() []string {
	lines := append(g.reportHead("STATUS REPORT"), " TANK")
	for _, t := range g.doc.Tanks {
		if a, ok := g.active[t.ID]; ok {
			lines = append(lines, fmt.Sprintf(" %4d %s", g.tankNo(t.ID), alarmTypeName(a.typeno)))
			continue
		}
		lines = append(lines, fmt.Sprintf(" %4d ALL FUNCTIONS NORMAL", g.tankNo(t.ID)))
	}
	return lines
}

// tankAlarmHistoryDisplay is the display I206 body.
func (g *Gauge) tankAlarmHistoryDisplay() []string {
	lines := append(g.reportHead("TANK ALARM HISTORY"),
		" TANK     PRODUCT               ALARM TYPE           DATE     TIME")
	for _, t := range g.doc.Tanks {
		var occurred []alarmRecord
		for _, r := range g.history {
			if r.alarm.tankID == t.ID && r.state == alarmStateOccurred {
				occurred = append(occurred, r)
			}
		}
		if len(occurred) == 0 {
			continue
		}
		for _, r := range occurred {
			lines = append(lines, fmt.Sprintf(" TANK %d %-20s %-20s %s",
				r.alarm.tankNo, g.productName(t.ID), alarmTypeName(r.alarm.typeno), alarmDate(r.ts)))
		}
	}
	return lines
}

// fullInventoryDisplay is the display I231 body.
func (g *Gauge) fullInventoryDisplay() []string {
	lines := append(g.reportHead("FULL INVENTORY REPORT"),
		" TANK PRODUCT                     VOLUME    ULLAGE   HEIGHT   WATER    TEMP   FULL VOLUME")
	for _, t := range g.doc.Tanks {
		vol := float64(g.core.Stock(t.ID))
		cap := float64(g.core.Capacity(t.ID))
		lines = append(lines, fmt.Sprintf(" %4d %-20s %12.0f %10.0f %8.2f %6.2f %6.2f %12.0f",
			g.tankNo(t.ID), g.productName(t.ID), vol, cap-vol,
			g.heightOf(t, vol), 0.0, productTemp, cap))
	}
	return lines
}

// relayStatusDisplay is the display I406 body. The simulator has no
// relays, so the report carries the title only.
func (g *Gauge) relayStatusDisplay() []string {
	return append(g.reportHead("RELAY STATUS"), " RELAY STATUS: NONE")
}
