# forecourt-sim

Open-source simulators of fuel-station forecourt equipment: a virtual
forecourt controller, dispensers and a semi-integrated payment
terminal on contracts of our own design, plus an ESC/POS receipt
printer and a tank gauge speaking the public command sets.
Integration software is developed without hardware; for the printer
and the tank gauge a real device replaces the simulator by changing
a host and a port. The controller, dispensers and payment terminal
speak this repository's own contract, so a real device plugs in
through software that speaks the same contract.

## Start here

Prerequisites: docker with the compose plugin, and make. Nothing
else: no Go, no Python, no Node on the host, the containers carry
every toolchain. The engine can be local or remote: a remote engine
is a docker context (below). The pinned toolchain images (golang,
python, node) pull from Docker Hub at first build; their digests are
pinned in the Makefile.

Three commands to a running station:

    make compose-up
    curl -s http://127.0.0.1:17100/healthz
    make compose-down

`compose-up` builds the image and starts the station. `up -d`
returns before the station answers (and a cold engine builds the
image first, which takes minutes): treat healthz as the gate and
retry it for up to 30 seconds.

    for i in $(seq 30); do curl -sf http://127.0.0.1:17100/healthz && break; sleep 1; done

Where to curl from: every port publishes on the loopback of the
ENGINE HOST only, because the control plane has no authentication.
On a local engine that is your loopback. On a remote engine, curl
on the engine host itself (ssh in and curl, or forward the port);
the image is built FROM scratch, so there is no shell or curl
inside the container to exec.

Every make target runs its containers on the docker context named
by ENGINE. ENGINE is optional: unset, the targets use your current
docker context. Point it at your engine when the current context is
something else:

    make compose-up ENGINE=<context>

The station starts scenario-free. The built-in golden scenario arms
only when you opt in:

    FORECOURT_SIM_SCENARIO=golden make compose-up

Ports: compose publishes five of the seven documented listeners
(controller 17001, dispensers 17010, payment 17020, printer 17030,
control 17100), all on the engine host's loopback. The tank gauge
(17040) and the fleet controller command line (17050) are not part
of the compose front door: the gauge stays inside the container and
the FSC listener is off in the compose command. Drive those
surfaces with the RUNBOOK's one-container pattern.

A stale volume from an older setup: `compose-down` removes the
volume compose created, but a volume it only adopted (an unlabeled
leftover) survives it. Remove it once by hand, with the same
context rule as every docker command:

    docker volume rm forecourt-sim_sim-data

Then follow RUNBOOK.md: every task, the exact command, the output to
expect, and the troubleshooting list. The map of the system is
ARCHITECTURE.md; the wire reference is docs/contract/; the clients
are clients/python and clients/typescript.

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
operation is reachable from a device interface.

## Resilience

The control plane rate limits: past the per-connection burst of 100
requests per second the answer is 429 with a Retry-After
(`-control-rate-limit`, 0 disables), and a connection that never
completes its request headers is closed after ten seconds. The fcc,
dispenser, payment and printer listeners cap their live connections
at 64 and shed the rest; the tank gauge and fleet controller ports
serve one session at a time. GET /metrics exposes the operation
counters in Prometheus text format, the station lifecycle events land
as JSON lines on stderr, and the recorder proxy bounds its dial and
idle time and breaks its circuit against a dead target instead of
exiting. None of this touches the transcript or the virtual clock: a
recorded run with a scrape in the middle is byte-identical to one
without. SIGINT and SIGTERM stop the station, the single-device
subcommands and the recorder cleanly (replay has no long-running
work to interrupt). The rate
limit is the abuse bound of an unauthenticated plane, not access
control: keep every listener on the loopback.

## Odoo integration proof

`internal/e2e/odoo_test.go` proves one simulated fuel sale against a
real Odoo Community server: the test starts postgres 16 and Odoo
containers on the same docker engine through its HTTP API, drives a
sale through the controller contract, and reconciles the product,
the tank drop and the order total with the simulator transaction.
The point_of_sale screens are not driven; the order-model path
reconciles the data a POS session would sync. The test is behind the
`integration` build tag and `FORECOURT_SIM_ODOO_TEST=1`; run it with
`make odoo-integration`<!-- doccheck: integration-only -->, one run at a time, against a throwaway
instance (it acts as admin and changes the company currency).

## Legal

Apache-2.0. Vendor names describe what a profile documents; no
affiliation, endorsement or certification, and no vendor document is
reproduced. See NOTICE. No regulated measurement is claimed.
