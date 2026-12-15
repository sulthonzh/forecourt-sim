# Control plane contract (v1)

Transport: HTTP with JSON bodies, on its own listener (default
127.0.0.1:17100). QA only. The control plane has no authentication and
must not be exposed beyond the host; every default bind is the
loopback interface. Device interfaces and the control plane are
separate listeners with no route between them: a device-interface
message sent to the control plane is rejected, and a control type sent
to a device port answers error code unknown_type. A connection whose
request is not fully read within ten seconds (headers or body; the
rate limiter only sees completed requests, so a stalled request
otherwise sits outside every bound) is closed by the read deadline.

## Endpoints

| Endpoint | Method | Request body | Response |
|---|---|---|---|
| /healthz | GET | none | {"ok":true,"version":"dev"} |
| /station | GET | none | the station document (station.json) |
| /clock | GET | none | clockState |
| /clock | POST | clockInput (advance_ms and/or speed; advance_ms is rejected outside manual clock mode) | clockState after the change |
| /devices | GET | none | device states: fuelling-point statuses, dispenser status, payment references, printer counters |
| /actions | POST | action | {"accepted":true} or an error body |
| /faults | GET | none | the list of faults and their on/off state |
| /faults | POST | fault | the updated fault list |
| /scenarios | GET | none | the built-in scenario names |
| /scenarios | POST | {"name": string} | starts a built-in scenario from now |
| /snapshots | GET | none | the list of snapshots |
| /snapshots | POST | {"name": string} (optional) | the created snapshot (id, ts, clock_nanos) |
| /reset | POST | resetInput (snapshot_id optional) | {"restored":true,"clock_nanos":nanos} |
| /oracle | GET | none | oracleReport: per tank opening, delivered, sold, expected, gauge, variance, stale |
| /recordings | GET | none | recorder status ({"recording":bool,"path":string}) |
| /metrics | GET | none | Prometheus text format: the forecourt_sim_* metric families |

The oracle's gauge column is a five-second sample of the station's
internal stock: a scan refreshes it every five seconds and the
gauge_stale fault stops the refresh, so the oracle verifies the
ledger against the internal truth, not against an independent
measurement. The tank gauge listener is a separate surface: it reads
the live stock on every request and ignores the gauge_stale fault
(see contract/atg.md). None of these values is a regulated
measurement; see the metrology disclaimer in NOTICE.

Errors are `{"error":{"code","message"}}` with status 400 (bad input)
or 404 (unknown path or resource). All bodies are JSON. A
device-interface message (a type starting with request. or event.) sent
to POST /actions is rejected with 400: no device message is a control
action.

Action types: authorise, preset, stop, lock, unlock, clear, set_price,
nozzle_up, nozzle_down, keypad_preset, tag_read, card_inserted,
payment_outcome, qr_scan, delivery, fill_zero, set_fill_mode.

Example: contracts/v1/examples/control-bodies.json. The control paths
of this repository are its own; a pack that proposes /simulator/v1
paths is a different proposal.

### Transport behaviors

| Behavior | Contract |
|---|---|
| X-Request-Id | echo-only: a request carrying the header gets the same value back on the response and on the transcript's ctl_req/ctl_res records; a request without one grows none |
| HEAD | joins GET so a monitor's HEAD probe answers like GET (net/http strips the response body itself); POST endpoints reject HEAD through the path dispatch |
| body cap | a POST body past the 1 MiB cap answers 413 with the frozen bad_request code in the body |

## Rate limiting

Every request is answered through a per-connection token bucket:
`-control-rate-limit N` (default 100, 0 disables) allows N requests
per second per TCP connection with a burst of N, and a global
bucket of 10N refilling 10N per second guards the whole plane. The
per-connection table holds 4096 keys and sweeps idle keys after 60
seconds; past the cap a new key is judged by the global bucket
only. Past the limit the answer is 429 with a Retry-After header of
whole seconds and the error body code `rate_limited`. This is the
abuse bound of an unauthenticated plane, not access control: keep
the listener on the loopback. The limit keys on the connection's
RemoteAddr: do not place the plane behind a shared reverse proxy,
or every client shares one key and the per-connection budget
collapses to a per-proxy budget. The buckets run on the wall clock
(the virtual clock stands still in manual mode). Direct in-process
Get and Post calls are not limited, and a rejection is never
written to a transcript.

## Metrics

GET /metrics answers the Prometheus text format (Content-Type
text/plain) with the `forecourt_sim_*` families: messages_total
(surface, dir), unknown_commands_total (surface),
oversized_dropped_total (surface), events_broadcast_total
(surface), connections_shed_total (listener), write_timeouts_total
(listener), control_requests_total
(endpoint, method, status), device_connections (listener),
control_inflight, fcc_mute_queue_depth, fcc_muted and
printer_unknown_commands, plus the wave-5 series:
last_activity_seconds (listener: the wall-clock second of the last
completed read on fsc and atg), fcc_mute_dropped_total,
printer_dropped_receipts_total, control_read_deadline_drops_total,
transcript_records_total, transcript_bytes_total and
transcript_dropped_total. The connections_shed_total family covers
every listener including control, and the oversized_dropped_total
family covers every surface including printer. The scrape is
answered before the router's
dispatch: it writes no transcript record, consumes no station
sequence number, and a scrape during a recorded run leaves the
transcript byte-identical to a run without one. POST /metrics
answers 404. The scrape itself passes through the rate limit like
any other request.

The out counters count hand-off, not delivery:
`forecourt_sim_messages_total{dir="out"}` increments when a frame is
handed to the send path, before the socket write. Muted (queued) frames
and frames whose write fails or is discarded still count, and the count
is taken before the write on purpose: it keeps the value deterministic
under load. Counting after a checked write would depend on write
scheduling.

Versioning policy: docs/contract/versioning.md.
