# forecourt-sim

Open-source simulators of fuel-station forecourt equipment: a virtual
forecourt controller, dispensers and a semi-integrated payment terminal
on contracts of our own design, plus an ESC/POS receipt printer and a
tank gauge speaking the public command sets. Integration software is
developed without hardware; for the printer and the tank gauge a real
device replaces the simulator by changing a host and a port (the gauge
consoles answer on RS-232 in the field, so the swap goes through a
serial gateway or a network-attached console). The controller,
dispensers and payment terminal speak this repository's own contract,
so a real device plugs in through software that speaks the same
contract.

## What is faithful and what is not

| Device | Faithfulness |
|---|---|
| Receipt printer | ESC/POS subset, byte level (public command set) |
| Tank gauge | Veeder-Root serial format for legacy consoles (TLS2 manual): envelope, checksum, float format and 15 function codes, byte level; TCP on port 17040, Franklin profile on 8001 |
| Fleet controller command line (opt-in listener, port 17050) | the FSC3000 terminal session and command set as a behaviour model; the CF transaction retrieval records, per CRLF pacing and two digit checksum follow the published appendix A bytes (the header is a behaviour model: the published transaction count and quantity sum prefix are omitted) |
| Controller, dispensers, payment terminal | behaviour model on the open contract in contracts/v1; nothing is copied verbatim: public behaviour is modelled on this repository's own contracts with citations (the controller state table and transaction columns follow the public Technotrade PTS-2 guide), and the two implemented wire formats, the ESC/POS subset and the Veeder-Root serial gauge format, are public |
| Vendor facts (ports, serial parameters, device inventories) | carried as data with citations in profiles/ and the generated faithfulness matrix |

The device simulators make no outbound connection (the recorder proxy
is the only exception, and it is operator-driven). Device interfaces
and the control plane are separate listeners; no control-plane
operation is reachable from a device interface (device-port action
types are separate from control-plane endpoints).

## Resilience

The control plane rate limits: past the per-connection burst of 100
requests per second the answer is 429 with a Retry-After
(`-control-rate-limit`, 0 disables). The fcc, dispenser, payment
and printer listeners cap their live connections at 64 and shed the
rest; the tank gauge and fleet controller ports serve one session
at a time, so a second client waits in the listen backlog. GET
/metrics exposes the
operation counters in Prometheus text format, the station lifecycle
events land as JSON lines on stderr, and the recorder proxy bounds
its dial and idle time and breaks its circuit against a dead target
instead of exiting. None of this touches the transcript or the
virtual clock: a recorded run with a scrape in the middle is
byte-identical to one without. The rate limit is the abuse bound of
an unauthenticated plane, not access control: keep every listener on
the loopback (docs/contract/control.md,
docs/contract/recorder.md).

## Quick start

The make targets run the toolchains in containers on your Docker
engine; set `ENGINE=<context>` when your Docker context is not the
default.

    make compose-up
    curl -s http://127.0.0.1:17100/healthz
    make compose-down

or the docker one-liner:

    docker run --rm -p 127.0.0.1:17001:17001 -p 127.0.0.1:17100:17100 forecourt-sim

The ports publish on the host's loopback interface only, because the
control plane has no authentication. The compose file maps all ports on
the host's loopback interface only, but `docker run -P` or
`-p 17100:17100` exposes the unauthenticated control plane on every
host interface. Clients for Python and TypeScript
live in clients/; the full walkthrough is docs/quickstart.md, the
message reference is docs/contract/, and the tank gauge speaks the
public Veeder-Root serial format (docs/contract/atg.md).

## Odoo integration proof

Scope: the proof books the sale through Odoo's order model (sale.order
plus its line, payment and receipt attachment) over XML-RPC. The
point_of_sale screens are not driven: a POS session, the touchscreen
order flow and the on-screen payment are unproven. Unblocking them
needs a browser driver container plus a stdlib WebDriver client (or a
Playwright MCP evidence run), budgeted as its own work item; the
order-model path already reconciles the data a POS session would sync.

`internal/e2e/odoo_test.go` proves one simulated fuel sale against a
real Odoo Community server. The station boots in process, the test
starts postgres 16 and Odoo Community 20 containers on the same docker
engine it runs on (through the Docker Engine HTTP API over the unix
socket, no docker CLI and no third party Go dependency), initialises a
throwaway database with the base and sale modules, and reconciles:

- the fuel product is created in Odoo at the simulator price,
- one sale is driven through the controller contract (authorise,
  nozzle up on the control plane, clock advance, transaction event),
- the tank gauge port reports the stock drop by the sold volume,
- a sale order line carries the exact volume and amount of the
  simulator transaction and the Odoo order total equals the pump
  amount.

The test is behind the `integration` build tag and the
`FORECOURT_SIM_ODOO_TEST=1` switch, so the default `go test ./...`
never touches docker. Run it with `make odoo-integration`, or point
`FORECOURT_SIM_ODOO_URL` at an already running Odoo to skip the
container bootstrap. The instance must be a throwaway: the test acts
as admin and changes the company currency, then creates products,
partners, orders and attachments. Containers and the network are
labelled `forecourt-sim-odoo-itest`, are removed at the end of the
run, and any leftover from a crashed run is swept by the next one.
Run one test at a time: the sweep targets the shared daemon. The CI
workflow runs the same test as the `odoo-integration` job, serialised
with a concurrency group.

## Legal

Apache-2.0. Vendor names describe what a profile documents; no
affiliation, endorsement or certification, and no vendor document is
reproduced. See NOTICE. No regulated measurement is claimed.
