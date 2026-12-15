// SPDX-License-Identifier: Apache-2.0
// Package fsc simulates the OPW Petro Vend FSC3000 fleet controller
// command line: an opt-in TCP listener that speaks the terminal
// session of the command-line configuration guide and the computer
// formatted (CF) transaction retrieval of its appendix, reading its
// truth from the station core and the virtual clock. It never routes
// to the HTTP control plane. Facts are cited in the profile and the
// contract page; no vendor text is reproduced.
package fsc

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The two termination codes the transaction stream carries: the
// simulator records granted sales only. I is the normal termination;
// Z marks the sale the manager pump-on command authorised.
const (
	termNormal      = "I"
	termManager     = "Z"
	pumpOnUser      = "manager"
	defaultMaxFuelL = 10 // position max fuel in litres (the SET PUMP ON preset volume)
)

// Checksum renders the two digit computer format checksum: the sum of
// the decimal values of the ASCII characters of s, keeping the last
// two digits. The published worked example sums "/ABC" to 245 and
// prints 45.
func Checksum(s string) string {
	sum := 0
	for i := 0; i < len(s); i++ {
		sum += int(s[i])
	}
	return fmt.Sprintf("%02d", sum%100)
}

// cfFieldCodes is the fixed field set the simulator transmits: date
// and time, transaction number, fuel type, pump and hose, quantity,
// price, total and receipt status.
const cfFieldCodes = "bcfghijn"

// cfHeader is the header line of a computer format answer: the field
// codes, a slash and the two digit checksum, then CRLF. The checksum
// covers the line up to the slash that introduces it, so for the
// header it covers the codes alone.
func cfHeader() string {
	return cfFieldCodes + "/" + Checksum(cfFieldCodes) + "\r\n"
}

// padInt renders v in decimal, zero padded to width; a value wider
// than the field is emitted in full (an IDR unit price overflows the
// documented five digit price field and the record carries it whole).
func padInt(v int64, width int) string {
	s := strconv.FormatInt(v, 10)
	if len(s) >= width {
		return s
	}
	return strings.Repeat("0", width-len(s)) + s
}

// cfRecord renders one complete computer format record including the
// CRLF: the transmission sequence number and the termination code
// every record carries, then the coded fields of the fixed set, all
// slash separated, closed by the checksum of the line up to the slash
// that introduces the checksum.
func cfRecord(seq int64, term string, t contract.Transaction, fuelType, pumpNo int) string {
	b := txnStamp(t).Format("010220061504") // MMDDYYYYHHMM
	c := padInt(t.TransactionID, 4)
	f := padInt(int64(fuelType), 2)
	g := padInt(int64(pumpNo), 2) + "1" // one hose per simulated fuelling point
	h := padInt(int64(t.VolumeML), 7)
	i := padInt(int64(t.UnitPriceMinor)*1000, 5)
	j := padInt(int64(t.AmountMinor)*100, 9)
	n := "0" // no receipt issuance is recorded on this surface
	body := fmt.Sprintf("%d/%s/%s/%s/%s/%s/%s/%s/%s/%s", seq, term, b, c, f, g, h, i, j, n)
	return body + "/" + Checksum(body) + "\r\n"
}

// cfCond is one WHERE condition of a retrieval command.
type cfCond struct {
	field string // date, time, card, vehicle or account
	op    string // "=", "<" or ">"
	value string
}

// cfQuery is the parsed shape of a transaction retrieval command.
type cfQuery struct {
	single   bool     // a numeric transaction number was given
	transID  int64    // the requested transaction number
	conds    []cfCond // the WHERE conditions, combined with AND
	cfFormat bool     // the CF suffix was present
}

// parseCFQuery parses the transaction retrieval command with the SHOW
// verb already stripped: TRANSACTION [n] or TRANSACTIONS [WHERE ...
// [AND ...]] [CF]. The command words are case insensitive and the
// published abbreviations (TRANS, WH, DAT, TIM) are accepted; date
// and time values carry spaces, so the conditions are split on AND.
func parseCFQuery(line string) (*cfQuery, error) {
	up := strings.ToUpper(strings.TrimSpace(line))
	q := &cfQuery{}
	if strings.HasSuffix(up, " CF") {
		q.cfFormat = true
		up = strings.TrimSpace(strings.TrimSuffix(up, "CF"))
	} else if up == "CF" {
		q.cfFormat = true
		up = ""
	}
	if up == "" {
		return nil, fmt.Errorf("no transaction command")
	}
	words := strings.SplitN(up, " ", 2)
	head := words[0]
	rest := ""
	if len(words) > 1 {
		rest = strings.TrimSpace(words[1])
	}
	switch head {
	case "TRANSACTIONS", "TRANS", "TRANSACTION":
		if head != "TRANSACTIONS" && rest != "" && isDigits(firstWord(rest)) {
			// TRANS 22 and TRANSACTION 22 name one transaction; the
			// numeric word cannot open a WHERE clause
			q.single = true
			q.transID, _ = strconv.ParseInt(firstWord(rest), 10, 64)
			rest = strings.TrimSpace(strings.TrimPrefix(rest, firstWord(rest)))
		}
	default:
		return nil, fmt.Errorf("unknown command %q", head)
	}
	if rest == "" {
		return q, nil
	}
	for _, chunk := range splitAnd(rest) {
		chunk = strings.TrimSpace(chunk)
		// every documented condition carries its own WHERE token
		chunk = stripWhere(chunk)
		if chunk == "" {
			continue
		}
		cond, err := parseCond(chunk)
		if err != nil {
			return nil, err
		}
		q.conds = append(q.conds, cond)
	}
	return q, nil
}

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i >= 0 {
		return s[:i]
	}
	return s
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// splitAnd splits on the AND separator, ignoring case.
func splitAnd(s string) []string {
	parts := []string{}
	up := strings.ToUpper(s)
	for {
		i := strings.Index(up, " AND ")
		if i < 0 {
			parts = append(parts, s)
			return parts
		}
		parts = append(parts, s[:i])
		s = s[i+len(" AND "):]
		up = up[i+len(" AND "):]
	}
}

// stripWhere removes a leading WHERE or WH token.
func stripWhere(s string) string {
	up := strings.ToUpper(s)
	if strings.HasPrefix(up, "WHERE ") {
		return strings.TrimSpace(s[len("WHERE "):])
	}
	if strings.HasPrefix(up, "WH ") {
		return strings.TrimSpace(s[len("WH "):])
	}
	return s
}

// parseCond parses one FIELD OP VALUE condition.
func parseCond(s string) (cfCond, error) {
	opAt := strings.IndexAny(s, "=<>")
	if opAt < 0 {
		return cfCond{}, fmt.Errorf("condition %q carries no comparison", s)
	}
	name := strings.ToUpper(strings.TrimSpace(s[:opAt]))
	var field string
	switch name {
	case "DATE", "DAT":
		field = "date"
	case "TIME", "TIM":
		field = "time"
	case "CARD":
		field = "card"
	case "VEHICLE":
		field = "vehicle"
	case "ACCOUNT":
		field = "account"
	default:
		return cfCond{}, fmt.Errorf("unknown condition field %q", name)
	}
	return cfCond{field: field, op: string(s[opAt]), value: strings.TrimSpace(s[opAt+1:])}, nil
}

// monthNames maps the three letter month tokens of the date values.
var monthNames = map[string]time.Month{
	"JAN": time.January, "FEB": time.February, "MAR": time.March,
	"APR": time.April, "MAY": time.May, "JUN": time.June,
	"JUL": time.July, "AUG": time.August, "SEP": time.September,
	"OCT": time.October, "NOV": time.November, "DEC": time.December,
}

// parseDateValue reads a "MMM DD,YYYY" date value.
func parseDateValue(v string) (time.Time, error) {
	up := strings.ToUpper(strings.TrimSpace(v))
	sp := strings.IndexByte(up, ' ')
	if sp < 0 {
		return time.Time{}, fmt.Errorf("date value %q carries no day", v)
	}
	month, ok := monthNames[up[:sp]]
	if !ok {
		return time.Time{}, fmt.Errorf("date value %q carries an unknown month", v)
	}
	dayYear := strings.ReplaceAll(up[sp+1:], ",", " ")
	fields := strings.Fields(dayYear)
	if len(fields) != 2 || !isDigits(fields[0]) || !isDigits(fields[1]) {
		return time.Time{}, fmt.Errorf("date value %q is not MMM DD,YYYY", v)
	}
	day, _ := strconv.Atoi(fields[0])
	year, _ := strconv.Atoi(fields[1])
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC), nil
}

// parseTimeValue reads a time of day in the 12 hour "h:mm AM/PM" form
// or the 24 hour "HH:MM" form and returns the minute of the day.
func parseTimeValue(v string) (int, error) {
	up := strings.ToUpper(strings.TrimSpace(v))
	half := 0
	am := false // an AM suffix was consumed
	switch {
	case strings.HasSuffix(up, " AM"):
		am = true
		up = strings.TrimSpace(strings.TrimSuffix(up, "AM"))
	case strings.HasSuffix(up, " PM"):
		half = 12
		up = strings.TrimSpace(strings.TrimSuffix(up, "PM"))
	}
	parts := strings.Split(up, ":")
	if len(parts) != 2 || !isDigits(parts[0]) || !isDigits(parts[1]) {
		return 0, fmt.Errorf("time value %q is not HH:MM", v)
	}
	h, _ := strconv.Atoi(parts[0])
	m, _ := strconv.Atoi(parts[1])
	if half == 12 {
		if h == 0 || h > 12 {
			return 0, fmt.Errorf("time value %q carries a 12 hour clock hour", v)
		}
		if h != 12 {
			h += 12
		}
	} else if am && h == 12 {
		h = 0 // 12:xx AM is midnight, not noon; a bare 12:xx is the 24 hour noon
	}
	if h > 23 || m > 59 {
		return 0, fmt.Errorf("time value %q is out of range", v)
	}
	return h*60 + m, nil
}

// txnStamp parses a transaction timestamp; an unparsable stamp keeps
// the zero time and matches nothing.
func txnStamp(t contract.Transaction) time.Time {
	ts, err := time.Parse(contract.TsLayout, t.Ts)
	if err != nil {
		return time.Time{}
	}
	return ts
}

// matchTxn reports whether one transaction satisfies every condition
// (they combine with AND). The card, vehicle and account fields are
// not carried by the simulator's records, so conditions on them
// never match.
func matchTxn(t contract.Transaction, conds []cfCond) bool {
	ts := txnStamp(t)
	for _, c := range conds {
		ok := false
		switch c.field {
		case "date":
			want, err := parseDateValue(c.value)
			if err != nil {
				return false
			}
			have := time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, time.UTC)
			ok = compareDate(have, want, c.op)
		case "time":
			want, err := parseTimeValue(c.value)
			if err != nil {
				return false
			}
			have := ts.Hour()*60 + ts.Minute()
			ok = compareInt(have, want, c.op)
		case "card", "vehicle", "account":
			ok = false
		}
		if !ok {
			return false
		}
	}
	return true
}

// compareDate applies one of the three comparison operators to two
// day resolution times.
func compareDate(have, want time.Time, op string) bool {
	switch op {
	case "=":
		return have.Equal(want)
	case "<":
		return have.Before(want)
	case ">":
		return have.After(want)
	}
	return false
}

// compareInt applies one of the three comparison operators to two
// minute-of-day values.
func compareInt(have, want int, op string) bool {
	switch op {
	case "=":
		return have == want
	case "<":
		return have < want
	case ">":
		return have > want
	}
	return false
}

// cfStream paces one computer format answer: the header and the first
// record leave with the command answer, every further record needs a
// CRLF from the computer, the line "//" closes the stream after the
// last record and the computer's X aborts with the backslash line.
type cfStream struct {
	header  string
	records []string
	pos     int
	started bool
	done    bool
}

// newCFStream builds the paced answer for a header line and the
// already rendered records.
func newCFStream(header string, records []string) *cfStream {
	return &cfStream{header: header, records: records}
}

// step answers one paced step for the received line. An empty line is
// the computer's CRLF and paces the stream; the bare X character
// aborts. Any other input (whitespace bearing lines included) is
// ignored in both paths: only the bare forms act. An empty return
// means the stream sends nothing.
func (s *cfStream) step(line string) string {
	if s.done {
		return ""
	}
	if line == "X" {
		s.done = true
		return "\\\r\n"
	}
	if line != "" {
		return ""
	}
	if !s.started {
		s.started = true
		if len(s.records) == 0 {
			s.done = true
			return s.header + "//\r\n"
		}
		out := s.header + s.records[0]
		s.pos = 1
		return out
	}
	if s.pos < len(s.records) {
		out := s.records[s.pos]
		s.pos++
		return out
	}
	s.done = true
	return "//\r\n"
}
