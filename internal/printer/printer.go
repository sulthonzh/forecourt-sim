// SPDX-License-Identifier: Apache-2.0
package printer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// lineInfo is the per-line metadata the wire commands set; only the
// alignment reaches the text log prefix, bold stays internal.
type lineInfo struct {
	align byte // 0 left, 1 center, 2 right
	bold  bool
}

// The bounds of the parser: the line cap bounds one line of
// printable bytes, the receipt-lines cap bounds one open receipt (a
// real printer's page length: the receipt auto-cuts), and the
// receipt ceiling bounds the files minted per run (docs/bounds.md).
const (
	maxLineBytes    = 4096
	maxReceiptLines = 2048
	maxReceipts     = 10000
)

// Printer parses the ESC/POS subset:
//
//	1B 40     initialize
//	32..126   printable bytes accumulate a line (other bytes are
//	          ignored and counted in unknown_commands)
//	0A        line feed, ends the line
//	1B 64 n   end the line and feed n blank lines (feeds are paper
//	          movement, not printed lines)
//	1B 45 n   bold on (1) or off (0)
//	1B 61 n   align: 0 left, 1 center, 2 right
//	1D 56 m   full (0) or partial (1) cut; the cut closes the receipt
//
// Unknown two-byte commands are skipped and counted. A cut closes the
// receipt: it is written as receipt-<n>.json and receipt-<n>.txt when
// a data directory is set. No image is rendered.
type Printer struct {
	// mu guards every mutable field; each exported method takes it
	// for the whole call and never calls out while holding it.
	mu      sync.Mutex
	dataDir string

	seq        int64
	linesTotal int64
	cuts       int64
	unknown    int64

	buf       []byte
	align     byte
	bold      bool
	lines     []string
	meta      []lineInfo
	byteCount int64
	lastID    int64
	pending   []byte // a trailing partial command waiting for its bytes

	// lineFull marks a line that passed the line cap: the excess is
	// dropped until the line ends, and the accept loop drops the
	// feeding connection (the flag travels out as the write's
	// oversized result).
	lineFull bool
	// droppedReceipts counts cuts past the per-run receipt ceiling
	// (no file minted for them).
	droppedReceipts int64
	// observer receives the bounds events (receipt_dropped); it
	// fires after mu releases, the printer never calls out while
	// holding its lock.
	observer func(event string)
}

// New returns a printer; receipts are written under dataDir when it is
// not empty.
func New(dataDir string) *Printer {
	return &Printer{dataDir: dataDir}
}

// Write consumes raw bytes and returns every receipt the write
// closed plus whether the write pushed the current line past the
// line cap: the caller (the accept loop) drops the feeding
// connection when it is true. A command split across writes (its
// prefix ended the previous write) completes when its remaining
// bytes arrive.
func (p *Printer) Write(b []byte) ([]contract.Receipt, bool) {
	p.mu.Lock()
	var events []string
	closed, oversized := p.write(b, &events)
	p.mu.Unlock()
	p.fire(events)
	return closed, oversized
}

// write is the parse loop under mu. The bounds events queue in
// events and fire after the unlock.
func (p *Printer) write(b []byte, events *[]string) ([]contract.Receipt, bool) {
	if len(p.pending) > 0 {
		combined := make([]byte, 0, len(p.pending)+len(b))
		combined = append(combined, p.pending...)
		combined = append(combined, b...)
		p.pending = nil
		b = combined
	}
	var closed []contract.Receipt
	oversized := false
	i := 0
	for i < len(b) {
		c := b[i]
		switch c {
		case 0x1B, 0x1D:
			// how many bytes this command still needs
			need := 2
			if i+1 < len(b) {
				switch {
				case c == 0x1B && (b[i+1] == 'd' || b[i+1] == 'E' || b[i+1] == 'a'):
					need = 3
				case c == 0x1D && b[i+1] == 'V':
					need = 3
				}
			}
			if i+need > len(b) {
				// keep the partial command for the next write
				p.pending = append(p.pending, b[i:]...)
				return closed, oversized
			}
			p.byteCount += 2
			cmd, param := c, b[i+1]
			i += 2
			switch cmd {
			case 0x1B:
				switch param {
				case '@':
					p.buf = p.buf[:0]
					p.lineFull = false
					p.align = 0
					p.bold = false
				case 'd', 'E', 'a':
					n := b[i]
					i++
					p.byteCount++
					switch param {
					case 'd':
						p.flushLine(&closed, events)
					case 'E':
						p.bold = n == 1
					case 'a':
						if n <= 2 {
							p.align = n
						}
					}
				default:
					p.unknown++
				}
			case 0x1D:
				if param == 'V' {
					i++
					p.byteCount++
					p.cut(&closed, events)
				} else {
					p.unknown++
				}
			}
		case 0x0A:
			p.byteCount++
			i++
			p.flushLine(&closed, events)
		default:
			if c >= 32 && c <= 126 {
				if !p.lineFull {
					p.buf = append(p.buf, c)
					if len(p.buf) > maxLineBytes {
						// the line passed the cap mid-line:
						// the excess is dropped from here on
						// and the accept loop drops the
						// feeding connection
						p.buf = p.buf[:maxLineBytes]
						p.lineFull = true
						oversized = true
					}
				}
			} else {
				p.unknown++
			}
			p.byteCount++
			i++
		}
	}
	return closed, oversized
}

// flushLine ends the current line if it holds content. A receipt at
// its line cap auto-cuts first (a real printer's page length) and
// the new line starts the fresh receipt; the auto-cut lands in out,
// and a cut past the receipt ceiling queues the receipt_dropped
// event through events.
func (p *Printer) flushLine(out *[]contract.Receipt, events *[]string) {
	if len(p.buf) == 0 {
		return
	}
	line := string(p.buf)
	p.buf = p.buf[:0]
	p.lineFull = false
	if len(p.lines) >= maxReceiptLines {
		p.cut(out, events)
	}
	p.lines = append(p.lines, line)
	p.meta = append(p.meta, lineInfo{align: p.align, bold: p.bold})
	p.linesTotal++
}

// cut closes the current receipt, writes its files and resets the
// open-receipt state. A cut past the per-run receipt ceiling still
// closes for the client but mints no file: the data directory stays
// bounded, the drop counts and reaches the observer.
func (p *Printer) cut(out *[]contract.Receipt, events *[]string) {
	p.flushLine(out, events)
	p.seq++
	p.cuts++
	rc := contract.Receipt{
		ReceiptID: p.seq,
		Lines:     append([]string(nil), p.lines...),
		Cuts:      1,
		Bytes:     int(p.byteCount),
	}
	p.lastID = p.seq
	if p.seq > maxReceipts {
		p.droppedReceipts++
		if events != nil {
			*events = append(*events, "receipt_dropped")
		}
	} else {
		p.writeReceipt(&rc)
	}
	p.lines = nil
	p.meta = nil
	p.byteCount = 0
	*out = append(*out, rc)
}

func (p *Printer) writeReceipt(rc *contract.Receipt) {
	if p.dataDir == "" {
		return
	}
	if b, err := json.Marshal(rc); err == nil {
		os.WriteFile(filepath.Join(p.dataDir, "receipt-"+strconv.FormatInt(rc.ReceiptID, 10)+".json"), b, 0o644)
	}
	var sb []byte
	prefixes := make([]byte, 0, len(rc.Lines))
	for _, m := range p.metaSnapshot() {
		switch m.align {
		case 1:
			prefixes = append(prefixes, 'C')
		case 2:
			prefixes = append(prefixes, 'R')
		default:
			prefixes = append(prefixes, 'L')
		}
	}
	for i, line := range rc.Lines {
		sb = append(sb, prefixes[i], ' ')
		sb = append(sb, line...)
		sb = append(sb, '\n')
	}
	os.WriteFile(filepath.Join(p.dataDir, "receipt-"+strconv.FormatInt(rc.ReceiptID, 10)+".txt"), sb, 0o644)
}

// SetObserver installs the bounds observer: it receives
// receipt_dropped (a cut past the per-run ceiling, no file minted).
// A nil observer (the default) removes it.
func (p *Printer) SetObserver(fn func(event string)) {
	p.mu.Lock()
	p.observer = fn
	p.mu.Unlock()
}

// fire hands the queued bounds events to the observer after the
// unlock.
func (p *Printer) fire(events []string) {
	if len(events) == 0 {
		return
	}
	p.mu.Lock()
	fn := p.observer
	p.mu.Unlock()
	if fn == nil {
		return
	}
	for _, ev := range events {
		fn(ev)
	}
}

// droppedReceiptCount is how many cuts past the per-run ceiling
// closed without minting files (the tests).
func (p *Printer) droppedReceiptCount() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.droppedReceipts
}

// Status is the printer device state.
func (p *Printer) Status() contract.PrinterStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return contract.PrinterStatus{
		State:           "online",
		Receipts:        p.seq,
		Lines:           p.linesTotal,
		Cuts:            p.cuts,
		UnknownCommands: p.unknown,
	}
}

// Accessors for tests: the open receipt's lines, metadata, bold flag
// and the last closed receipt id.
func (p *Printer) currentLines() []string  { return p.lines }
func (p *Printer) currentMeta() []lineInfo { return p.meta }
func (p *Printer) boldNow() bool           { return p.bold }
func (p *Printer) lastReceiptID() int64    { return p.lastID }

func (p *Printer) metaSnapshot() []lineInfo { return p.meta }

// Counters is the serializable counter state (snapshot support).
type Counters struct {
	Seq     int64 `json:"seq"`
	Lines   int64 `json:"lines"`
	Cuts    int64 `json:"cuts"`
	Unknown int64 `json:"unknown_commands"`
}

// ExportCounters captures the counter state.
func (p *Printer) ExportCounters() Counters {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Counters{Seq: p.seq, Lines: p.linesTotal, Cuts: p.cuts, Unknown: p.unknown}
}

// ImportCounters restores the counter state.
func (p *Printer) ImportCounters(c Counters) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq = c.Seq
	p.linesTotal = c.Lines
	p.cuts = c.Cuts
	p.unknown = c.Unknown
	p.lastID = c.Seq
}
