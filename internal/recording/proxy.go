// SPDX-License-Identifier: Apache-2.0
// Package recording: the TCP recording proxy (recorder subcommand).
// This is the only file permitted to dial out (internal/style).
package recording

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// ProxyConfig configures the recording proxy. Zero duration fields
// mean no deadline; a zero breaker threshold disables the breaker.
type ProxyConfig struct {
	// Listen is the proxy's listen address, Target the address it
	// forwards to, Out the transcript path and Endpoint the record
	// kind (fcc, dispenser, payment, printer; empty means fcc).
	Listen   string
	Target   string
	Out      string
	Endpoint string

	// DialTimeout bounds the dial and every upstream write; zero
	// disables it. The client side carries no deadline.
	DialTimeout time.Duration
	// IdleTimeout is the upstream idle read deadline: an upstream
	// that stays silent this long ends the exchange; zero disables
	// it.
	IdleTimeout time.Duration
	// BreakerThreshold is the consecutive failures before the breaker
	// opens; zero disables it. BreakerCooldown is how long the open
	// state lasts before the single half-open probe.
	BreakerThreshold int
	BreakerCooldown  time.Duration
	// Log receives the proxy lifecycle events; nil is silent.
	Log *oplog.Logger
}

// Proxy listens, dials the target and records both directions of
// every exchange. NDJSON endpoints (fcc, dispenser, payment) are
// parsed frame by frame; the printer endpoint records base64 chunks.
// A dead target no longer exits the proxy: the failed dial counts
// against the breaker, and while it is open the accepted client
// connection is closed at once with no forged frames. The first pump
// to end closes both connections, so nothing hangs and an upstream
// that goes silent ends at the idle deadline. It returns when the
// context ends; the transcript ends with it.
func Proxy(ctx context.Context, cfg ProxyConfig) (int, error) {
	var inKind, outKind string
	switch cfg.Endpoint {
	case "fcc", "":
		inKind, outKind = "fcc_in", "fcc_out"
	case "dispenser":
		inKind, outKind = "disp_in", "disp_out"
	case "payment":
		inKind, outKind = "pay_in", "pay_out"
	case "printer":
		inKind, outKind = "printer_in", "printer_out"
	default:
		return 2, fmt.Errorf("unknown endpoint kind %q", cfg.Endpoint)
	}
	f, err := os.Create(cfg.Out)
	if err != nil {
		return 1, fmt.Errorf("transcript: %w", err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	var seqMu sync.Mutex
	seq := int64(0)
	next := func() int64 { seqMu.Lock(); seq++; n := seq; seqMu.Unlock(); return n }
	now := func() string { return time.Now().UTC().Format(contract.TsLayout) }
	// writeMu guards the shared writer (the pumps record from two
	// goroutines per connection) and ended keeps the end record
	// last: a straggler record after the end would make replay
	// refuse the file exactly as if the recorder had been killed.
	var writeMu sync.Mutex
	ended := false
	writeRec := func(rec contract.TranscriptRecord) {
		b, err := json.Marshal(rec)
		if err != nil {
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if ended {
			return
		}
		w.Write(b)
		w.WriteByte('\n')
		w.Flush()
	}
	writeEnd := func() {
		b, err := json.Marshal(contract.TranscriptRecord{Kind: "end", Ts: now(), Seq: next()})
		if err != nil {
			return
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if ended {
			return
		}
		ended = true
		w.Write(b)
		w.WriteByte('\n')
		w.Flush()
	}
	writeRec(contract.TranscriptRecord{Kind: "header", Ts: now(), Seq: next()})
	log := cfg.Log
	brk := newBreaker(cfg.BreakerThreshold, cfg.BreakerCooldown, time.Now, log)
	l, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return 1, fmt.Errorf("listen: %w", err)
	}
	log.Log("info", "proxy_listening", map[string]any{
		"listen": cfg.Listen, "target": cfg.Target, "endpoint": cfg.Endpoint,
	})
	// active tracks every live client->upstream pair so the stop
	// can end the pumps too: without closing them, a pump straggler
	// keeps copying (and trying to record) after the run returned.
	var connsMu sync.Mutex
	active := map[net.Conn]net.Conn{}
	closeActive := func() {
		connsMu.Lock()
		pairs := make([]net.Conn, 0, len(active)*2)
		for c, u := range active {
			pairs = append(pairs, c, u)
		}
		active = map[net.Conn]net.Conn{}
		connsMu.Unlock()
		for _, conn := range pairs {
			conn.Close()
		}
	}
	go func() {
		<-ctx.Done()
		l.Close()
		closeActive()
	}()
	dialer := net.Dialer{Timeout: cfg.DialTimeout}
	for {
		client, err := l.Accept()
		if err != nil {
			writeEnd()
			log.Log("info", "proxy_stopped", nil)
			return 0, nil
		}
		if !brk.allow() {
			client.Close()
			log.Log("warn", "proxy_shed", nil)
			continue
		}
		up, err := dialer.Dial("tcp", cfg.Target)
		if err != nil {
			client.Close()
			brk.dialFail()
			log.Log("warn", "proxy_dial_failed", map[string]any{"error": err.Error()})
			continue
		}
		brk.dialOK()
		connsMu.Lock()
		active[client] = up
		connsMu.Unlock()
		record := func(kind string, raw []byte) {
			rec := contract.TranscriptRecord{Kind: kind, Conn: 1, Ts: now(), Seq: next()}
			if cfg.Endpoint == "printer" {
				rec.Raw = base64.StdEncoding.EncodeToString(raw)
			} else {
				line := raw
				rec.Msg = json.RawMessage(strings.TrimRight(string(line), "\r\n"))
			}
			writeRec(rec)
		}
		// pump copies one direction, recording every frame. Reads
		// from the upstream carry the rolling idle deadline; writes
		// to the upstream carry the dial deadline. A read that ends
		// at the idle deadline counts as a breaker failure; the
		// first received upstream frame ends the failure run.
		pump := func(src, dst net.Conn, kind string, fromUpstream bool) {
			firstFrame := true
			r := bufio.NewReader(src)
			if cfg.Endpoint == "printer" {
				buf := make([]byte, 4096)
				for {
					if fromUpstream && cfg.IdleTimeout > 0 {
						_ = src.SetReadDeadline(time.Now().Add(cfg.IdleTimeout))
					}
					n, err := src.Read(buf)
					if n > 0 {
						if fromUpstream && firstFrame {
							firstFrame = false
							brk.upstreamFrame()
						}
						chunk := make([]byte, n)
						copy(chunk, buf[:n])
						record(kind, chunk)
						if !fromUpstream && cfg.DialTimeout > 0 {
							_ = dst.SetWriteDeadline(time.Now().Add(cfg.DialTimeout))
						}
						if _, werr := dst.Write(chunk); werr != nil {
							return
						}
					}
					if err != nil {
						if fromUpstream && isTimeout(err) {
							brk.upstreamTimeout()
							log.Log("warn", "proxy_upstream_timeout", nil)
						}
						return
					}
				}
			}
			for {
				if fromUpstream && cfg.IdleTimeout > 0 {
					_ = src.SetReadDeadline(time.Now().Add(cfg.IdleTimeout))
				}
				frame, err := server.ReadFrame(r)
				if err != nil {
					if fromUpstream && isTimeout(err) {
						brk.upstreamTimeout()
						log.Log("warn", "proxy_upstream_timeout", nil)
					}
					return
				}
				if fromUpstream && firstFrame {
					firstFrame = false
					brk.upstreamFrame()
				}
				b, _ := json.Marshal(frame)
				record(kind, b)
				if !fromUpstream && cfg.DialTimeout > 0 {
					_ = dst.SetWriteDeadline(time.Now().Add(cfg.DialTimeout))
				}
				if _, werr := dst.Write(append(b, '\n')); werr != nil {
					return
				}
			}
		}
		done := make(chan struct{}, 2)
		go func() { pump(up, client, outKind, true); done <- struct{}{} }()
		go func() { pump(client, up, inKind, false); done <- struct{}{} }()
		// the first pump to end closes both connections, so a client
		// that disconnects first also drops the upstream connection
		go func() {
			<-done
			client.Close()
			up.Close()
			<-done
		}()
	}
}

// isTimeout reports whether err is a network timeout.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
