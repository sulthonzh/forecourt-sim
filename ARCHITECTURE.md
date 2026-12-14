# Architecture

One Go binary simulates a fuel-station forecourt so integration
software can be developed without hardware. This document explains
the shape of the system, the invariants that hold it together, the
resilience patterns it implements, and the practices an open-source
contributor needs to work in it. Every claim names the file that
proves it.

## The shape

```
cmd/forecourt-sim        the binary; subcommands: station, fcc,
                          dispenser, payment, printer, recorder, replay
internal/cli              flags, validation, wiring
internal/app              the station assembly: listeners, engines,
                          snapshot/restore, the control router
internal/fcc              the controller surface (NDJSON contract)
internal/fsc              the fleet controller command line (the OPW
                          Petro Vend FSC3000 CLI and CF format)
internal/atg              the tank gauge (the Veeder-Root serial
                          format; the TLS-HLD profile)
internal/dispenser        the dispenser surface (NDJSON contract)
internal/payment          the payment terminal surface and dialogs
internal/printer          the ESC/POS printer subset
internal/server           the shared NDJSON device server: framing
                          and the per-listener connection caps
internal/core             the station truth: stock, prices, ledger
internal/fp               the fuelling-point state machine
internal/control          the control plane (HTTP, separate
                          listener; rate limiting and /metrics)
internal/clock            the deterministic virtual clock
internal/recording        the recording proxy, its circuit breaker
                          and the replay engine
internal/oracle           the independent stock verification
internal/contract         the message types mirroring the schemas
internal/jsonschema       the schema validator
internal/metrics          the hand-rolled Prometheus-text renderer
internal/oplog            the JSON-lines operation log
internal/style            the guard tests: characters, imports, dials
internal/profiles         the 51 cited vendor profiles
contracts/v1              the wire schemas and examples
```

The layering rule: `contract` defines the messages, `core` owns the
truth, each device package turns core state into its wire format on
its own listener, `app` assembles them, `cli` runs them. The device
packages never import each other; the import guards in
`internal/style/style_test.go` fail the build if they try.

## The invariants

These are encoded as tests, not documents:

- **Separation of planes.** The device interfaces and the control
  plane are separate listeners with no route between them. Sending
  every control-only action type to every device socket answers
  `unknown_type` with the station fingerprint unchanged
  (`internal/e2e/separation_test.go`).
- **The core is never on a POS-facing wire.** What a point of sale
  sees is the device contracts; the station truth stays behind them
  (`internal/app/app.go` wires the devices over the core).
- **No outbound connections.** The only dial in non-test code is the
  recorder proxy, which is operator-driven; the guard matches every
  dial pattern including the http client shortcuts
  (`internal/style/style_test.go`).
- **Loopback by default.** Every listener binds 127.0.0.1 unless the
  operator overrides; a table-driven test pins every flag default
  (`internal/cli/cli_test.go`).
- **Determinism.** The same seed produces byte-identical transcripts;
  a different seed diverges (`internal/e2e/determinism_test.go`).
- **Race freedom.** The suite runs under `-race` in CI and in
  `make check` (`.github/workflows/ci.yml`).

## The resilience patterns

Input validation: every envelope passes the schema subset validator
(`internal/jsonschema`); unknown message types answer `unknown_type`;
money and volumes are integer minor units and milli-litres with the
core rejecting negative prices and non-positive deliveries
(`internal/core/core.go`); the FSC bounds every numeric argument
(`internal/fsc/set.go` `atoiIn`); the gauge rejects frames that do
not open with SOH and close with ETX (`internal/atg/protocol.go`).

Defensive programming: the printer buffers commands split across
writes and counts unknown commands instead of executing them
(`internal/printer/printer.go`); the gauge answers the fixed 9999
frame for unknown codes; the FSC refuses what it does not
understand with one simulator-worded line; every line reader caps
the line at 1024 bytes and drops the connection past it
(`internal/fsc/fsc.go`, `internal/atg/atg.go`). The bounds policy
collects every cap with its shipped default and its past-bound
behavior: `docs/bounds.md`.

Graceful degradation: the fault plane (`POST /faults`) degrades each
device on demand - the printer goes offline while receipts still
generate, the gauge reading goes stale while the live listener keeps
answering, the payment dialog can time out to `timeout_unknown` and
be reversed; the mute mode queues events per subscriber instead of
dropping the session (`internal/fcc/fcc.go`).

Fault isolation: each device is its own listener on its own port -
a client that misbehaves against the printer cannot touch the
controller or the control plane; the gauge and fleet controller
listeners serve one session at a time, and the fcc, dispenser,
payment and printer listeners cap their live connections at 64, so
excess connections are shed at once, and every device-facing
write carries a five second deadline, so a client that stops
reading is dropped instead of stalling the event drain
(`internal/fsc/fsc.go`, `internal/atg/atg.go`,
`internal/server/server.go`, `internal/app/app.go`). The plane
separation is pinned twice: an import guard holds that the device
and codec packages never import the control plane, the app, the
metrics or the oplog (`internal/style/style_test.go`), and e2e
tests hold that the control-plane-only request types answer
`unknown_type` on device sockets while the station state stands
still (`internal/e2e/separation_test.go`).

Timeouts and retries: the virtual clock carries every simulator
timer - the pump sentry windows, the payment dialog limits, the
QRIS expiry, the FSC lockout expiry and idle drop; the replay
engine reproduces timer order exactly. The recorder proxy bounds
its own wall-clock exchanges: a five second dial and upstream
write deadline and a five minute upstream idle deadline
(`internal/recording/proxy.go`). The Python clients set five
second deadlines on every exchange (`clients/python`), and so do
both TypeScript clients: the controller socket its frame exchange
and the control client its fetch calls (a five second AbortSignal
timeout, overridable per client)
(`clients/typescript/src/control.ts`).

Circuit breakers: the FSC login suspends for thirty virtual minutes
after six failures, and the suspension lives on the controller so a
reconnect meets it (`internal/fsc/fsc.go`); the payment terminal
refuses a new sale while a dialog is open, which is the
per-resource breaker for that device. The recorder proxy runs a
closed/open/half_open breaker on its dial: five consecutive dial
failures or upstream idle timeouts open it, it sheds accepted
client connections closed-at-once for the thirty second cooldown,
then one probe goes through and a failed probe reopens while a
successful one recovers (`internal/recording/breaker.go`).

Idempotency: every request envelope carries an id; the response with
the matching id is the answer and re-sends get the stored response,
not a second effect (`internal/fcc`, pinned by the negative suite's
duplicate test); the FSC transaction buffer dedupes by transaction
id and is cleared on restore so reused numbers are never swallowed
(`internal/fsc/fsc.go`, `internal/e2e/e2e_fsc_test.go`).

Rate limiting and load shedding: the control plane answers every
request through a per-connection token bucket (default 100 requests
per second per TCP connection with a burst of the same, a global
bucket of ten times the rate, 429 with a whole-second Retry-After
past it; `-control-rate-limit`, 0 disables) - the abuse bound of an
unauthenticated plane, not access control
(`internal/control/limiter.go`); the fcc, dispenser, payment and
printer listeners cap their live connections at 64 and shed the
rest closed-at-once, no bytes sent (`internal/server`), while the
tank gauge and fleet controller ports serve one connection at a
time and leave the rest queued in the listen backlog, with no close
and no count (`internal/atg/atg.go`, `internal/fsc/fsc.go`); the
muted subscriber queue is bounded at 4096
events and drops the oldest (`internal/fcc/fcc.go`).

Redundancy: the snapshot and restore path recovers the whole station
state; the recording proxy captures every wire exchange and the
replay engine reproduces it; the oracle verifies the ledger against
an independently sampled gauge reading (`internal/oracle`).

Observability: every state change is broadcast as a sequenced,
timestamped event; the control plane exposes GET /metrics with the
`forecourt_sim_*` families (wire messages per surface and
direction, unknown commands, oversized drops, event broadcasts,
connection sheds, control requests, device connections, control
inflight, the fcc mute queue and fault state, the printer unknown
commands), rendered by hand with no client library and excluded
from transcripts (`internal/metrics`, `internal/app/metrics.go`);
the operation log writes JSON lines of station lifecycle events
(`internal/oplog`); the control plane exposes `/devices`, `/clock`,
`/faults`, `/oracle` and `/recordings`; the recorder writes a
transcript; receipts are files; the e2e prints reconciliation lines
a human can read.

### What is still an approximation

- The control plane has no authentication: the rate limit is an
  abuse bound, not access control. Keep it on the loopback.
- /metrics carries no breaker series and the proxy has no status
  listener: the operation log is the proxy's status surface,
  because the station polling the proxy would break the
  no-outbound-dial invariant.
- The per-connection limiter table holds 4096 keys with a 60 second
  idle sweep; past the cap, new keys are judged by the global
  bucket only.
- A shed device connection receives no bytes and no Retry-After.
- The recorder proxy's transcript records carry a hard-coded
  connection ordinal (1): the proxy records one logical connection
  ordinal, not per-client ordinals.
- Events emitted with zero subscribers are recorded live: the fcc
  surface records one fcc_out record per emitted output at the
  emission site (OnEmit fires before the fan-out), so an event with no
  subscriber still writes its record, and the replay engine's one
  record per event matches it.

## Open-source practices

Apache-2.0 with the trademark clause; `NOTICE` carries the
non-affiliation, no-endorsement, no-certification and
no-regulated-measurement disclaimers and the vendor catalogue
derived from the profiles. Every vendor fact in `profiles/` is a
paraphrase with a citation to a public source; the faithfulness
matrix in `docs/faithfulness-matrix.md` states what is implemented,
what is cited data and what is blocked. RUNBOOK.md carries every
task with commands verified against the tree. Conventional commits
with
bodies that state the reason. Test-first: every fix in the history
has its red test. CI runs the suite, the race detector, both
clients and the Odoo integration proof on every push; actions are
pinned to full-length SHAs; fork pull requests skip the self-hosted
runners. The publication procedure (runner retirement before the
visibility flip) is in `AGENTS.md`.

## Working in the repository

Build and test in containers: `make check` (gofmt, vet, the suite,
the race suite, the matrix diff, the build). Write the failing test
first. One commit per fix, pushed green. RUNBOOK.md carries every
task with the verified commands. Read `AGENTS.md` for the hard
rules: no third-party dependencies, no vendor text, no em dash,
en dash or section sign anywhere, money in integer minor units,
volumes in integer milli-litres.
