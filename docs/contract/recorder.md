# Recorder contract (v1)

Transport: none on its own; the recorder wraps every listener and
writes one transcript record per wire message, one JSON object per
line, to the -record path. The `recorder` subcommand runs a TCP
recording proxy between a client and a target.

## Record kinds

| kind | carries | meaning |
|---|---|---|
| header | seed, epoch, scenario, fill_mode, config | first line; the station configuration and determinism inputs |
| fcc_in / fcc_out | conn, msg | controller wire messages (msg is the envelope) |
| disp_in / disp_out | conn, msg | dispenser wire messages |
| pay_in / pay_out | conn, msg | payment wire messages |
| printer_in | conn, raw | ESC/POS bytes, base64 in raw |
| printer_out | conn, msg | the rendered receipt record |
| ctl_req / ctl_res | conn, msg | control plane request {"method","path","body"} and response {"status","body"} |
| end | ts | last line; the final virtual time |

Every record carries ts (virtual time) and seq (station wide, ordered).
Each listener assigns connection ordinals in accept order (conn, 1
upward); no peer addresses are recorded, so transcripts stay byte
comparable across runs.

Frames queued while the fcc is muted and flushed on unmute are
unrecorded, by design: the transcript carries the exchanges that
reached the wire, not the fcc's buffered frames.

## Replay

The replay engine parses the header, builds a fresh in-process station
with the same seed, epoch, scenario, fill mode and config, delivers the
input records (fcc_in, disp_in, pay_in, printer_in, ctl_req) in (ts,
seq) order, advancing the virtual clock to each record's ts first, and
compares every collected output with the recorded one by canonical
JSON equality. The report: {inputs, outputs, matched, mismatched}.
The transcript must start with the header and close with the end
record: SIGINT and SIGTERM end the station and the proxy cleanly (the
listeners close and the end record lands), so a Ctrl+C transcript
replays; only a kill -9 or a crash leaves the end record out, and
replay refuses such a file.

Example: contracts/v1/examples/recorder-transcript.json.

## Proxy resilience

The `recorder` subcommand's proxy bounds its own wall-clock
exchanges, and it never exits on a dead target:

- `-target-timeout` (default 5s, 0 disables) bounds the dial and
  every write to the upstream.
- `-target-idle-timeout` (default 5m, 0 disables) is the upstream
  idle read deadline: an upstream that stays silent this long ends
  the exchange. There is no deadline on the client side.
- The first pump to end closes both connections: a client that
  disconnects first also drops the upstream connection, and
  nothing hangs.
- A closed/open/half_open breaker guards the dial:
  `-breaker-threshold` (default 5 consecutive dial failures or
  upstream idle timeouts, 0 disables) opens it, and while it is
  open an accepted client connection is closed at once with no
  bytes sent; after `-breaker-cooldown` (default 30s) one
  half-open probe goes through, a failed probe reopens and a
  successful one recovers.

The lifecycle events (proxy_listening, proxy_stopped,
proxy_dial_failed, proxy_shed, proxy_upstream_timeout and every
breaker_state transition) go to the operation log on stderr. Sheds
and failed dials write no transcript records: the transcript
carries the exchanges that happened. The proxy's transcript
records carry a hard-coded connection ordinal (1).
