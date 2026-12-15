// SPDX-License-Identifier: Apache-2.0
// Package printer parses the ESC/POS subset and renders
// receipts as one JSON object and one text log per cut. No image and
// no bitmap font: image rendering is deferred.
package printer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

func feed(p *Printer, b []byte) []contract.Receipt {
	rc, oversized := p.Write(b)
	if oversized {
		panic("feed hit the line cap")
	}
	return rc
}

func TestHelloLine(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x40, 'H', 'e', 'l', 'l', 'o', 0x0A})
	st := p.Status()
	if st.Lines != 1 || st.Receipts != 0 || st.Cuts != 0 {
		t.Fatalf("want 1 line, 0 receipts, 0 cuts: %+v", st)
	}
	if p.currentLines()[0] != "Hello" {
		t.Fatalf("open receipt lines: %+v", p.currentLines())
	}
}

func TestCenteredLine(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x40, 0x1B, 0x61, 0x01, 'C', 'E', 'N', 'T', 'E', 'R', 0x0A})
	meta := p.currentMeta()
	if len(meta) != 1 || meta[0].align != 1 {
		t.Fatalf("want one centered line, got %+v", meta)
	}
}

func TestBoldFlag(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x40, 0x1B, 0x45, 0x01, 'B', 0x0A, 0x1B, 0x45, 0x00})
	meta := p.currentMeta()
	if len(meta) != 1 || !meta[0].bold {
		t.Fatalf("want one bold line, got %+v", meta)
	}
	if p.boldNow() {
		t.Fatal("bold must be off after 1B 45 00")
	}
}

func TestCutClosesReceipt(t *testing.T) {
	p := New("")
	rc := feed(p, []byte{0x1B, 0x40, 'A', 0x0A, 0x1B, 0x64, 0x02, 'B', 0x0A, 0x1D, 0x56, 0x00})
	if len(rc) != 1 {
		t.Fatalf("want one closed receipt, got %d", len(rc))
	}
	if len(rc[0].Lines) != 2 || rc[0].Lines[0] != "A" || rc[0].Lines[1] != "B" {
		t.Fatalf("receipt lines: %+v", rc[0].Lines)
	}
	if rc[0].Cuts != 1 || rc[0].ReceiptID != 1 {
		t.Fatalf("receipt: %+v", rc[0])
	}
	st := p.Status()
	if st.Receipts != 1 || st.Cuts != 1 || st.Lines != 2 {
		t.Fatalf("status after cut: %+v", st)
	}
	// the consumed byte count covers init, both lines, the feed and the cut
	if rc[0].Bytes != 12 {
		t.Fatalf("want 12 bytes for the receipt, got %d", rc[0].Bytes)
	}
}

func TestUnknownCommandCounted(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x39})
	if st := p.Status(); st.UnknownCommands != 1 || st.Lines != 0 {
		t.Fatalf("want 1 unknown command and no line: %+v", st)
	}
}

func TestUnhandledByteIgnoredAndCounted(t *testing.T) {
	p := New("")
	feed(p, []byte{0x0C})
	if st := p.Status(); st.UnknownCommands != 1 || st.Lines != 0 {
		t.Fatalf("want 1 unknown and no line: %+v", st)
	}
}

func TestReceiptFiles(t *testing.T) {
	dir := t.TempDir()
	p := New(dir)
	// align center for the first line, back to left for the second
	feed(p, []byte{0x1B, 0x40, 0x1B, 0x61, 0x01, 'H', 'I', 0x0A, 0x1B, 0x61, 0x00, 'L', 0x0A, 0x1D, 0x56, 0x00})
	raw, err := os.ReadFile(filepath.Join(dir, "receipt-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rc contract.Receipt
	if err := json.Unmarshal(raw, &rc); err != nil {
		t.Fatal(err)
	}
	if rc.ReceiptID != 1 || len(rc.Lines) != 2 || rc.Lines[0] != "HI" || rc.Lines[1] != "L" || rc.Cuts != 1 {
		t.Fatalf("receipt file: %+v", rc)
	}
	txt, err := os.ReadFile(filepath.Join(dir, "receipt-1.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(txt)), "\n")
	if len(lines) != 2 || lines[0] != "C HI" || lines[1] != "L L" {
		t.Fatalf("text log with alignment prefixes: %q", txt)
	}
}

func TestByteCountMatchesThePackExample(t *testing.T) {
	p := New("")
	in := []byte{0x1B, 0x40}
	in = append(in, []byte("FORECOURT SIM\nAMOUNT 100000\nTHANK YOU\n")...)
	in = append(in, 0x1D, 0x56, 0x00)
	rc := feed(p, in)
	if len(rc) != 1 || rc[0].Bytes != 43 || len(rc[0].Lines) != 3 {
		t.Fatalf("want one receipt of 43 bytes and 3 lines, got %+v", rc)
	}
}

func TestSecondReceiptIncrementsIDs(t *testing.T) {
	p := New("")
	cut := []byte{0x1D, 0x56, 0x00}
	feed(p, append([]byte{0x1B, 0x40, 'A', 0x0A}, cut...))
	feed(p, append([]byte{'B', 0x0A}, cut...))
	if st := p.Status(); st.Receipts != 2 || st.Cuts != 2 {
		t.Fatalf("want 2 receipts and cuts: %+v", st)
	}
	if id := p.lastReceiptID(); id != 2 {
		t.Fatalf("want receipt id 2, got %d", id)
	}
}

// TestSplitCommandAcrossWrites feeds the init and the cut one byte at
// a time; the lines must still parse and the receipt must close with
// the right content (not the literal command bytes).
func TestSplitCommandAcrossWrites(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B})
	feed(p, []byte{0x40})
	feed(p, []byte{'O', 'K', 0x0A})
	var rc []contract.Receipt
	rc = append(rc, feed(p, []byte{0x1D})...)
	rc = append(rc, feed(p, []byte{0x56})...)
	rc = append(rc, feed(p, []byte{0x00})...)
	if len(rc) != 1 || len(rc[0].Lines) != 1 || rc[0].Lines[0] != "OK" {
		t.Fatalf("commands split across writes must still parse: %+v", rc)
	}
	if st := p.Status(); st.Lines != 1 || st.Cuts != 1 {
		t.Fatalf("status after the split cut: %+v", st)
	}
}

// TestConcurrentStatusAndWrite races Status against Write (which
// mutates the open receipt and counters) and cut-closing writes; the
// race detector must stay silent.
func TestConcurrentStatusAndWrite(t *testing.T) {
	p := New("")
	cut := []byte{0x1D, 0x56, 0x00}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			p.Status()
		}()
		go func(i int) {
			defer wg.Done()
			b := append([]byte{0x1B, 0x40}, []byte(fmt.Sprintf("R%d\n", i))...)
			_, _ = p.Write(append(b, cut...))
		}(i)
	}
	wg.Wait()
	if st := p.Status(); st.Receipts != 8 || st.Cuts != 8 || st.Lines != 8 {
		t.Fatalf("want 8 receipts, cuts and lines: %+v", st)
	}
}

// TestSplitAlignKeepsItsParameter feeds the align command with its
// parameter in a separate write; the next line must be centered.
func TestSplitAlignKeepsItsParameter(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x40})
	feed(p, []byte{0x1B, 0x61})
	feed(p, []byte{0x01})
	feed(p, []byte{'C', 0x0A})
	meta := p.currentMeta()
	if len(meta) != 1 || meta[0].align != 1 {
		t.Fatalf("align split across writes must apply: %+v", meta)
	}
}

// TestReceiptLineCapAutoCuts: the 2049th line auto-cuts the full
// receipt (a real printer's page length) and printing continues on a
// fresh receipt.
func TestReceiptLineCapAutoCuts(t *testing.T) {
	p := New("")
	var b []byte
	for i := 0; i < maxReceiptLines; i++ {
		b = append(b, "Lx\n"...)
	}
	b = append(b, "y\n"...)
	b = append(b, 0x1D, 'V', 0)
	closed, oversized := p.Write(b)
	if oversized {
		t.Fatal("this stream must not trip the line cap")
	}
	if len(closed) != 2 {
		t.Fatalf("the 2049th line must auto-cut the full receipt: got %d receipts", len(closed))
	}
	if len(closed[0].Lines) != maxReceiptLines {
		t.Fatalf("the auto-cut receipt must hold the cap of lines, got %d", len(closed[0].Lines))
	}
	if len(closed[1].Lines) != 1 {
		t.Fatalf("the fresh receipt must carry the 2049th line, got %d lines", len(closed[1].Lines))
	}
}

// TestReceiptCeilingMintsNoFilePastIt: the 10001st cut still closes
// for the client but mints no files, counts one dropped receipt and
// fires the observer once.
func TestReceiptCeilingMintsNoFilePastIt(t *testing.T) {
	dir := t.TempDir()
	p := New(dir)
	var events []string
	p.SetObserver(func(event string) { events = append(events, event) })
	cut := []byte{0x1D, 'V', 0}
	var b []byte
	for i := 0; i < maxReceipts+1; i++ {
		b = append(b, cut...)
	}
	closed, _ := p.Write(b)
	if len(closed) != maxReceipts+1 {
		t.Fatalf("every cut still closes: got %d receipts", len(closed))
	}
	if got := p.droppedReceiptCount(); got != 1 {
		t.Fatalf("the cut past the ceiling must count one dropped receipt, got %d", got)
	}
	if len(events) != 1 || events[0] != "receipt_dropped" {
		t.Fatalf("the observer must see one receipt_dropped, got %v", events)
	}
	if _, err := os.Stat(filepath.Join(dir, "receipt-"+strconv.Itoa(maxReceipts+1)+".json")); !os.IsNotExist(err) {
		t.Fatalf("the receipt past the ceiling must mint no file: stat err %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "receipt-1.json")); err != nil {
		t.Fatalf("the receipts under the ceiling stay minted: %v", err)
	}
}

// TestPrinterBoundDefaults pin the shipped bounds (docs/bounds.md):
// the line cap, the receipt-lines cap and the per-run receipt
// ceiling.
func TestPrinterBoundDefaults(t *testing.T) {
	if maxLineBytes != 4096 {
		t.Fatalf("maxLineBytes default: want 4096, got %d", maxLineBytes)
	}
	if maxReceiptLines != 2048 {
		t.Fatalf("maxReceiptLines default: want 2048, got %d", maxReceiptLines)
	}
	if maxReceipts != 10000 {
		t.Fatalf("maxReceipts default: want 10000, got %d", maxReceipts)
	}
}

// TestCutParameterConsumedNotInspected: every GS V parameter cuts
// alike: the m byte is consumed and counted but never inspected, so
// full (0) and partial (1) are indistinguishable on the wire and in
// the receipt (the byte count covers the m byte in both).
func TestCutParameterConsumedNotInspected(t *testing.T) {
	p0 := New("")
	rc0 := feed(p0, []byte{0x1B, 0x40, 'A', 0x0A, 0x1D, 0x56, 0x00})
	p1 := New("")
	rc1 := feed(p1, []byte{0x1B, 0x40, 'A', 0x0A, 0x1D, 0x56, 0x01})
	if len(rc0) != 1 || len(rc1) != 1 {
		t.Fatalf("every m value must cut: got %d and %d receipts", len(rc0), len(rc1))
	}
	if rc0[0].Bytes != rc1[0].Bytes {
		t.Fatalf("the m byte must count identically whatever its value: %d vs %d", rc0[0].Bytes, rc1[0].Bytes)
	}
}

// TestAlignParamPastTwoIgnoredSilently: ESC a with n above 2 leaves
// the alignment alone and is not counted unknown.
func TestAlignParamPastTwoIgnoredSilently(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x40, 0x1B, 0x61, 0x05, 'X', 0x0A})
	meta := p.currentMeta()
	if len(meta) != 1 || meta[0].align != 0 {
		t.Fatalf("n above 2 must leave the left alignment, got %+v", meta)
	}
	if st := p.Status(); st.UnknownCommands != 0 {
		t.Fatalf("the ignored alignment must not count unknown, got %d", st.UnknownCommands)
	}
}

// TestBoldParamTwoTurnsBoldOff: ESC E with n = 2 turns bold off like
// every value other than 1.
func TestBoldParamTwoTurnsBoldOff(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x40, 0x1B, 0x45, 0x01, 'B', 0x0A})
	if !p.boldNow() {
		t.Fatal("ESC E 1 must turn bold on")
	}
	feed(p, []byte{0x1B, 0x45, 0x02})
	if p.boldNow() {
		t.Fatal("ESC E 2 must turn bold off")
	}
}

// TestNonASCIIAndCarriageReturnCountedUnknown: bytes outside the
// printable range (0x80) and the carriage return (0x0D) drop from the
// line and each count unknown.
func TestNonASCIIAndCarriageReturnCountedUnknown(t *testing.T) {
	p := New("")
	feed(p, []byte{0x1B, 0x40, 'A', 0x80, 'B', 0x0D, 0x0A})
	if p.currentLines()[0] != "AB" {
		t.Fatalf("the non printable bytes must not print: %+v", p.currentLines())
	}
	if st := p.Status(); st.UnknownCommands != 2 || st.Lines != 1 {
		t.Fatalf("0x80 and CR must each count unknown: %+v", st)
	}
}

// TestTrailingPartialCommandNeverCloses: a command whose tail never
// arrives closes nothing at the end of the stream; the pending bytes
// complete on the next write (the reassembly rule).
func TestTrailingPartialCommandNeverCloses(t *testing.T) {
	p := New("")
	rc := feed(p, []byte{0x1B, 0x40, 'A', 0x0A, 0x1D})
	if len(rc) != 0 {
		t.Fatalf("a trailing partial command must close nothing, got %d receipts", len(rc))
	}
	if st := p.Status(); st.Cuts != 0 {
		t.Fatalf("no cut may be counted, got %+v", st)
	}
	rc = feed(p, []byte{0x56, 0x00})
	if len(rc) != 1 {
		t.Fatalf("the pending bytes must complete the cut on the next write, got %d receipts", len(rc))
	}
}
