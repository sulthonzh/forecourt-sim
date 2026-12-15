// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// The computer format (CF) retrieval tests: the checksum rule, the
// record and header layouts, the query parser and the pacing machine.
// The wire scope follows the stage C plan and the cited extraction.

// TestChecksumWorkedExample pins the checksum on the manual's worked
// example: the string "/ABC" sums 47+65+66+67 = 245 and the checksum
// keeps the last two digits, 45. A second literal pins the mod rule.
func TestChecksumWorkedExample(t *testing.T) {
	if got := Checksum("/ABC"); got != "45" {
		t.Fatalf("Checksum(/ABC) = %q, want 45", got)
	}
	if got := Checksum("ABC"); got != "98" {
		t.Fatalf("Checksum(ABC) = %q, want 98 (198 keeps the last two digits)", got)
	}
}

// cfTestTxn is one fixed sale: 12.345 litres at 10000 minor per litre
// (10000 mL, 123450 minor) sold by a cashier on 2027-01-05 14:30.
func cfTestTxn() contract.Transaction {
	return contract.Transaction{
		TransactionID: 22, FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		VolumeML: 12345, AmountMinor: 123450, UnitPriceMinor: 10000,
		Ts: "2027-01-05T14:30:00.000Z",
	}
}

// TestCFRecordLayout pins the record line: sequence number, the
// termination code and the fixed field set b c f g h i j n, all
// slash separated, closed by the checksum of the line before the
// slash that introduces it, and terminated by CRLF.
func TestCFRecordLayout(t *testing.T) {
	rec := cfRecord(1, termNormal, cfTestTxn(), 1, 1)
	if !strings.HasSuffix(rec, "\r\n") {
		t.Fatalf("the record must end with CRLF: %q", rec)
	}
	line := strings.TrimSuffix(rec, "\r\n")
	fields := strings.Split(line, "/")
	if len(fields) != 11 {
		t.Fatalf("want 10 slash separated fields plus the checksum, got %d: %q", len(fields), line)
	}
	want := []string{
		"1",            // the transmission sequence number
		termNormal,     // reason for termination: normal
		"010520271430", // b: MMDDYYYYHHMM
		"0022",         // c: transaction number, 4 digits
		"01",           // f: fuel type, 2 digits
		"011",          // g: pump 2 digits plus hose 1
		"0012345",      // h: quantity in milli-litres, 7 digits
		"10000000",     // i: price in thousandths, wider than 5 digits in full
		"012345000",    // j: total in hundredths, 9 digits
		"0",            // n: receipt status, not issued
		Checksum(strings.Join(fields[:10], "/")),
	}
	for i, w := range want {
		if fields[i] != w {
			t.Fatalf("field %d = %q, want %q (line %q)", i, fields[i], w, line)
		}
	}
	if fields[10] != Checksum(strings.Join(fields[:10], "/")) {
		t.Fatalf("the checksum must cover the line up to its own leading slash: %q", line)
	}
}

// TestCFRecordManagerTermination: the sale the manager command
// authorised carries termination Z.
func TestCFRecordManagerTermination(t *testing.T) {
	txn := cfTestTxn()
	txn.UserID = pumpOnUser
	rec := cfRecord(2, termManager, txn, 3, 4)
	fields := strings.Split(strings.TrimSuffix(rec, "\r\n"), "/")
	if fields[1] != termManager {
		t.Fatalf("the manager sale must carry termination Z, got %q", rec)
	}
	if fields[2] != "010520271430" || fields[4] != "03" || fields[5] != "041" {
		t.Fatalf("fuel type 3 and pump 4 hose 1 must render: %q", rec)
	}
}

// TestCFRecordWideValuesInFull: values wider than the documented
// field widths are emitted in full, never truncated.
func TestCFRecordWideValuesInFull(t *testing.T) {
	txn := cfTestTxn()
	txn.VolumeML = 123456789 // wider than 7 digits
	rec := cfRecord(1, termNormal, txn, 1, 1)
	if !strings.Contains(rec, "/123456789/") {
		t.Fatalf("a nine digit quantity must be emitted in full: %q", rec)
	}
}

// TestCFHeader pins the header line: the field codes, a slash and the
// two digit checksum of the codes, then CRLF. The codes b c f g h i
// j n sum to 827, so the checksum reads 27.
func TestCFHeader(t *testing.T) {
	if got, want := cfHeader(), "bcfghijn/27\r\n"; got != want {
		t.Fatalf("cfHeader() = %q, want %q", got, want)
	}
}

// TestParseCFQuery covers the retrieval grammar: the transaction
// words, the numeric single form, the CF suffix and the WHERE
// conditions with their abbreviations.
func TestParseCFQuery(t *testing.T) {
	cases := []struct {
		name    string
		line    string
		single  bool
		id      int64
		cf      bool
		conds   []cfCond
		wantErr bool
	}{
		{"all", "TRANSACTIONS", false, 0, false, nil, false},
		{"all abbreviated", "TRANS", false, 0, false, nil, false},
		{"all bare transaction", "TRANSACTION", false, 0, false, nil, false},
		{"all cf", "TRANSACTIONS CF", false, 0, true, nil, false},
		{"single", "TRANSACTION 22", true, 22, false, nil, false},
		{"single abbreviated", "TRANS 22 CF", true, 22, true, nil, false},
		{"where date equals", "TRANS WH DAT=JAN 5,2027", false, 0, false,
			[]cfCond{{field: "date", op: "=", value: "JAN 5,2027"}}, false},
		{"where date lower", "TRANSACTIONS WHERE DATE<FEB 1,2027", false, 0, false,
			[]cfCond{{field: "date", op: "<", value: "FEB 1,2027"}}, false},
		{"where time equals 12h", "TRANS WH TIM=5:00 PM", false, 0, false,
			[]cfCond{{field: "time", op: "=", value: "5:00 PM"}}, false},
		{"where time greater 24h", "TRANS WH TIM>17:00", false, 0, false,
			[]cfCond{{field: "time", op: ">", value: "17:00"}}, false},
		{"where and", "TRANS WH DAT=JAN 1,2027 AND WH TIM>5:00 PM CF", false, 0, true,
			[]cfCond{{field: "date", op: "=", value: "JAN 1,2027"},
				{field: "time", op: ">", value: "5:00 PM"}}, false},
		{"where without second where", "TRANSACTIONS WHERE DATE=JAN 1,2027 AND TIME>17:00 CF", false, 0, true,
			[]cfCond{{field: "date", op: "=", value: "JAN 1,2027"},
				{field: "time", op: ">", value: "17:00"}}, false},
		{"card", "TRANSACTIONS WHERE CARD=123", false, 0, false,
			[]cfCond{{field: "card", op: "=", value: "123"}}, false},
		{"vehicle", "TRANSACTIONS WHERE VEHICLE=4", false, 0, false,
			[]cfCond{{field: "vehicle", op: "=", value: "4"}}, false},
		{"account", "TRANSACTIONS WHERE ACCOUNT=9999", false, 0, false,
			[]cfCond{{field: "account", op: "=", value: "9999"}}, false},
		{"lower case", "trans wh dat=jan 5,2027 cf", false, 0, true,
			[]cfCond{{field: "date", op: "=", value: "JAN 5,2027"}}, false},
		{"unknown field", "TRANSACTIONS WHERE BOGUS=1", false, 0, false, nil, true},
		{"unknown word", "TOTALS", false, 0, false, nil, true},
	}
	for _, tc := range cases {
		q, err := parseCFQuery(tc.line)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("%s: want an error, got %+v", tc.name, q)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if q.single != tc.single || q.transID != tc.id || q.cfFormat != tc.cf {
			t.Fatalf("%s: single/id/cf = %v/%d/%v, want %v/%d/%v", tc.name,
				q.single, q.transID, q.cfFormat, tc.single, tc.id, tc.cf)
		}
		if len(q.conds) != len(tc.conds) {
			t.Fatalf("%s: %d conditions, want %d", tc.name, len(q.conds), len(tc.conds))
		}
		for i, c := range tc.conds {
			if q.conds[i] != c {
				t.Fatalf("%s: condition %d = %+v, want %+v", tc.name, i, q.conds[i], c)
			}
		}
	}
}

// TestParseTimeValueTwelveOclock: twelve o'clock must land on the
// right side of the meridiem: 12 AM is midnight, 12 PM is noon. The
// bare 24 hour forms never fold: 12:30 is noon, 00:05 is just after
// midnight.
func TestParseTimeValueTwelveOclock(t *testing.T) {
	midnight, err := parseTimeValue("12:00 AM")
	if err != nil || midnight != 0 {
		t.Fatalf("12:00 AM must parse to minute 0, got %d (%v)", midnight, err)
	}
	noon, err := parseTimeValue("12:00 PM")
	if err != nil || noon != 720 {
		t.Fatalf("12:00 PM must parse to minute 720, got %d (%v)", noon, err)
	}
	if m, _ := parseTimeValue("12:05 AM"); m != 5 {
		t.Fatalf("12:05 AM must parse to minute 5, got %d", m)
	}
	if m, _ := parseTimeValue("12:07 PM"); m != 12*60+7 {
		t.Fatalf("12:07 PM must parse to minute 727, got %d", m)
	}
	if m, _ := parseTimeValue("12:30"); m != 750 {
		t.Fatalf("the bare 24 hour 12:30 must parse to minute 750, got %d", m)
	}
	if m, _ := parseTimeValue("00:05"); m != 5 {
		t.Fatalf("the bare 24 hour 00:05 must parse to minute 5, got %d", m)
	}
}

// TestMatchTxn pins the condition matching against one transaction
// stamped 2027-01-05 14:30: card, vehicle and account fields are not
// carried by the simulator's records and never match.
func TestMatchTxn(t *testing.T) {
	txn := cfTestTxn()
	eq := []cfCond{{field: "date", op: "=", value: "JAN 5,2027"}}
	if !matchTxn(txn, eq) {
		t.Fatal("the transaction must match its own date")
	}
	gt := []cfCond{{field: "date", op: "<", value: "JAN 6,2027"}}
	if !matchTxn(txn, gt) {
		t.Fatal("JAN 5 must be lower than JAN 6")
	}
	lt := []cfCond{{field: "date", op: "<", value: "JAN 5,2027"}}
	if matchTxn(txn, lt) {
		t.Fatal("JAN 5 must not be lower than JAN 5")
	}
	pm := []cfCond{{field: "time", op: "=", value: "2:30 PM"}}
	if !matchTxn(txn, pm) {
		t.Fatal("14:30 must match 2:30 PM")
	}
	h24 := []cfCond{{field: "time", op: ">", value: "14:00"}}
	if !matchTxn(txn, h24) {
		t.Fatal("14:30 must be greater than 14:00")
	}
	before := []cfCond{{field: "time", op: "<", value: "2:00 PM"}}
	if matchTxn(txn, before) {
		t.Fatal("14:30 must not be lower than 2:00 PM")
	}
	card := []cfCond{{field: "card", op: "=", value: "123"}}
	if matchTxn(txn, card) {
		t.Fatal("no card field is carried, so nothing matches")
	}
	both := []cfCond{{field: "date", op: "=", value: "JAN 5,2027"}, {field: "time", op: ">", value: "3:00 PM"}}
	if matchTxn(txn, both) {
		t.Fatal("conditions combine with AND")
	}
	if _, err := parseDateValue("BOGUS"); err == nil {
		t.Fatal("an unparsable date value must be refused")
	}
	if _, err := parseTimeValue("BOGUS"); err == nil {
		t.Fatal("an unparsable time value must be refused")
	}
}

// TestCFStreamPacing pins the paced answer: the header and the first
// record leave at once, every further record needs an empty line,
// the line "//" closes after the last record and X aborts with the
// backslash line.
func TestCFStreamPacing(t *testing.T) {
	records := []string{"r1\r\n", "r2\r\n"}
	s := newCFStream("H\r\n", records)
	first := s.step("")
	if first != "H\r\nr1\r\n" {
		t.Fatalf("the first step must carry header and first record, got %q", first)
	}
	if got := s.step(""); got != "r2\r\n" {
		t.Fatalf("the second step must be the second record, got %q", got)
	}
	if got := s.step(""); got != "//\r\n" {
		t.Fatalf("the stream must close with //, got %q", got)
	}
	if got := s.step(""); got != "" {
		t.Fatalf("a closed stream must stay silent, got %q", got)
	}
}

// TestCFStreamEmpty: a query with no records answers the header and
// the closing line in one step.
func TestCFStreamEmpty(t *testing.T) {
	s := newCFStream("H\r\n", nil)
	if got := s.step(""); got != "H\r\n//\r\n" {
		t.Fatalf("the empty stream must answer header and // at once, got %q", got)
	}
}

// TestCFStreamAbort: the computer aborts with X and the simulator
// answers the single backslash line.
func TestCFStreamAbort(t *testing.T) {
	s := newCFStream("H\r\n", []string{"r1\r\n", "r2\r\n"})
	if got := s.step(""); got != "H\r\nr1\r\n" {
		t.Fatalf("first step: %q", got)
	}
	if got := s.step("X"); got != "\\\r\n" {
		t.Fatalf("the abort must answer the backslash line, got %q", got)
	}
	if got := s.step(""); got != "" {
		t.Fatalf("an aborted stream must stay silent, got %q", got)
	}
}

// TestCFStreamWhitespaceLinesAreIgnored: a whitespace-bearing line
// behaves identically in both paced paths: a spaces line never paces
// and a spaces padded X never aborts. The bare CRLF paces and the
// bare X aborts (docs/contract/fsc.md's bare CRLF letter).
func TestCFStreamWhitespaceLinesAreIgnored(t *testing.T) {
	s := newCFStream("H\r\n", []string{"r1\r\n", "r2\r\n"})
	if got := s.step("   "); got != "" {
		t.Fatalf("a spaces line must not pace, got %q", got)
	}
	if got := s.step("  X"); got != "" {
		t.Fatalf("a spaces padded X must not abort, got %q", got)
	}
	if got := s.step(""); got != "H\r\nr1\r\n" {
		t.Fatalf("the stream must still open on the bare CRLF, got %q", got)
	}
	if got := s.step("X"); got != "\\\r\n" {
		t.Fatalf("the bare X must still abort, got %q", got)
	}
}
