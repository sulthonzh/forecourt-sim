// Package recording: the TCP recording proxy (recorder subcommand).
// This is the only file permitted to dial out (internal/style).
package recording

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// Proxy listens, dials the target and records both directions of
// every exchange. NDJSON endpoints (fcc, dispenser, payment) are
// parsed frame by frame; the printer endpoint records base64 chunks.
// It returns when the context ends; the transcript ends with it.
func Proxy(ctx context.Context, listen, target, out, endpoint string) (int, error) {
	var inKind, outKind string
	switch endpoint {
	case "fcc", "":
		inKind, outKind = "fcc_in", "fcc_out"
	case "dispenser":
		inKind, outKind = "disp_in", "disp_out"
	case "payment":
		inKind, outKind = "pay_in", "pay_out"
	case "printer":
		inKind, outKind = "printer_in", "printer_out"
	default:
		return 2, fmt.Errorf("unknown endpoint kind %q", endpoint)
	}
	f, err := os.Create(out)
	if err != nil {
		return 1, fmt.Errorf("transcript: %w", err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	var seqMu sync.Mutex
	seq := int64(0)
	next := func() int64 { seqMu.Lock(); seq++; n := seq; seqMu.Unlock(); return n }
	now := func() string { return time.Now().UTC().Format(contract.TsLayout) }
	writeRec := func(rec contract.TranscriptRecord) {
		b, _ := json.Marshal(rec)
		w.Write(b)
		w.WriteByte('\n')
		w.Flush()
	}
	writeRec(contract.TranscriptRecord{Kind: "header", Ts: now(), Seq: next()})
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return 1, fmt.Errorf("listen: %w", err)
	}
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	for {
		client, err := l.Accept()
		if err != nil {
			writeRec(contract.TranscriptRecord{Kind: "end", Ts: now(), Seq: next()})
			return 0, nil
		}
		up, err := net.Dial("tcp", target)
		if err != nil {
			client.Close()
			return 1, fmt.Errorf("dial target: %w", err)
		}
		record := func(kind string, raw []byte) {
			rec := contract.TranscriptRecord{Kind: kind, Conn: 1, Ts: now(), Seq: next()}
			if endpoint == "printer" {
				rec.Raw = base64.StdEncoding.EncodeToString(raw)
			} else {
				line := raw
				rec.Msg = json.RawMessage(strings.TrimRight(string(line), "\r\n"))
			}
			writeRec(rec)
		}
		pump := func(src, dst net.Conn, kind string) {
			r := bufio.NewReader(src)
			if endpoint == "printer" {
				buf := make([]byte, 4096)
				for {
					n, err := src.Read(buf)
					if n > 0 {
						chunk := make([]byte, n)
						copy(chunk, buf[:n])
						record(kind, chunk)
						if _, werr := dst.Write(chunk); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}
			for {
				frame, err := server.ReadFrame(r)
				if err != nil {
					return
				}
				b, _ := json.Marshal(frame)
				record(kind, b)
				if _, werr := dst.Write(append(b, '\n')); werr != nil {
					return
				}
			}
		}
		go pump(up, client, outKind)
		go pump(client, up, inKind)
	}
}
