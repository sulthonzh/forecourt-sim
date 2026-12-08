# forecourt-sim

Open-source simulators of fuel-station forecourt equipment: a virtual
forecourt controller, dispensers, a semi-integrated payment terminal and
an ESC/POS receipt printer, on contracts of our own design. Integration
software is developed without hardware; a real device replaces a
simulator by changing a host and a port.

## What is faithful and what is not

| Device | Faithfulness |
|---|---|
| Receipt printer | ESC/POS subset, byte level (public command set) |
| Controller, dispensers, payment terminal | behaviour model on the open contract in contracts/v1; no vendor protocol is copied, because none is public |
| Tank gauge | stage B: the public Veeder-Root serial format for legacy consoles; stage A only reserves the listener |
| Vendor facts (ports, serial parameters, device inventories) | carried as data with citations in profiles/ and the generated faithfulness matrix |

The simulators make no outbound connection. Device interfaces and the
control plane are separate listeners; no control operation is reachable
from a device interface.

## Quick start

    docker run --rm -p 127.0.0.1:17001:17001 -p 127.0.0.1:17100:17100 forecourt-sim
    curl -s localhost:17100/healthz

The ports are published on the host's loopback interface only, because the
control plane has no authentication. See docs/quickstart.md for the full
walkthrough, clients for Python and TypeScript, and docs/contract/ for the
message reference.

## Legal

Apache-2.0. Vendor names describe what a profile documents; no
affiliation, endorsement or certification, and no vendor document is
reproduced. See NOTICE. No regulated measurement is claimed.
