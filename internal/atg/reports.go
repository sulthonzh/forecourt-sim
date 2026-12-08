package atg

import (
	"fmt"
	"strconv"
	"strings"
	"time"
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

// tankByNo resolves a wire tank number to a tank id (00 means all).
func (g *Gauge) tankByNo(no int) string {
	for _, t := range g.doc.Tanks {
		if g.tankNo(t.ID) == no {
			return t.ID
		}
	}
	return ""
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
			r.alarm.tankNo, "PRODUCT", alarmTypeName(r.alarm.typeno), state, alarmDate(r.ts)))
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
			r.alarm.tankNo, "PRODUCT", alarmTypeName(r.alarm.typeno), "CLEAR", alarmDate(r.ts)))
	}
	return lines
}
