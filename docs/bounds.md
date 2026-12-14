# Bounds policy

Every resource bound of every exposed surface, in one table: the
name, the shipped default, the unit, and what happens past the bound.
It exists so an integrator sizing an exposure never has to
reverse-engineer the caps out of the source. The doc is the spec: a
bound missing here is a bound the integrator cannot discover
(internal/style enforces the name coverage). The shipped values are
pinned by each owning package's table test, not by this doc.

Past-bound behaviors, in the order of preference the wave applied:

- drop: the connection closes at once (the anomaly counts).
- auto-cut: the artifact closes at its cap and work continues fresh.
- refuse: the connection is accepted and closed with no bytes.
- stop-and-signal: recording stops at a record boundary and one
  oplog line signals the stop (the file stays valid).

## The surfaces

| Bound | Default | Unit | Past the bound | Enforced in |
|---|---|---|---|---|
| controlReadTimeout | 10s | seconds | the request read closes (408 for stalled headers) | internal/app/app.go (the package var) |
| WriteTimeout | 5s | seconds | the write fails, the connection closes, write_timeouts_total moves | internal/server/server.go (the package var) |
| maxFrame | 1 MiB | bytes | drop, ErrFrameTooLarge, oversized_dropped_total moves | internal/server/server.go (ReadFrame) |
| MaxConns | 64 | connections | refuse: accepted then closed, no bytes, connections_shed_total moves | internal/server/server.go (the device listeners) |
| muteQueueCap | 4096 | frames | the oldest frame drops, fcc_mute_dropped_total moves (wave 5) | internal/fcc/fcc.go (emitToSinks, queueFor) |
| maxLineLength | 1024 | bytes, line including its newline | drop mid-accumulation, line_too_long, oversized_dropped_total{surface="fsc"} moves | internal/fsc/fsc.go (serveConn) |
| maxRequestBuffer | 1024 | bytes | drop, buffer_overflow, oversized_dropped_total{surface="atg"} moves | internal/atg/atg.go (serveConn) |
| -control-rate-limit | 100 (0 disables) | requests per second per connection | 429 rate_limited with Retry-After | internal/control/control.go (ServeHTTP), internal/cli/cli.go (the flag default) |

## The wave-5 bounds (each lands with its step)

| Bound | Default | Unit | Past the bound | Enforced in |
|---|---|---|---|---|
| ReadIdleTimeout | 15m | wall-clock seconds | drop the silent session, one idle_timeout oplog line, the slot frees (step 3) | internal/fsc/fsc.go and internal/atg/atg.go (serveConn, reset per completed read) |
| maxLineBytes | 4096 | printable bytes per line | drop the feeding connection mid-line, oversized_dropped_total{surface="printer"} moves (step 4) | internal/printer/printer.go (write) |
| maxReceiptLines | 2048 | lines per receipt | auto-cut: the receipt closes and printing continues on a fresh one (step 4) | internal/printer/printer.go (flushLine) |
| maxReceipts | 10000 | receipts per run | the cut still closes for the client but no file is minted; printer_dropped_receipts_total moves, one receipt_dropped oplog line per drop (step 4) | internal/printer/printer.go (cut) |
| control connection cap | 64 (server.MaxConns) | connections | refuse: accepted then closed, no bytes, connections_shed_total{listener="control"} moves (step 5) | internal/app/control_listener.go (Accept) |
| maxTranscriptBytes | 256 MiB | bytes | stop-and-signal: recording stops at a record boundary, transcript_capped oplog line, transcript_dropped_total moves; the end record still lands so the file stays replayable (step 6) | internal/app/transcript.go (write) |
| maxLedgerBytes | 256 MiB | bytes | stop-and-signal: the file stops at a record boundary, ledger_capped oplog line (step 6) | internal/core/core.go (appendLedger) |

## Deliberate postures

- The printer port has NO idle deadline: not flagged by the audit;
  its posture is bounded by the connection cap and the three parser
  bounds above. Revisit if an exposure argument changes.
- The transcript ceiling is the safety net, not a backup policy:
  external rotation (archive and delete, or start a new run) is the
  operator duty (RUNBOOK, Task 11). The data directory also collects
  receipt files: bounded at 10000 receipts per run, still an
  operator duty on long runs.
