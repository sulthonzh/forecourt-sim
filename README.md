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
| Tank gauge | Veeder-Root serial format for legacy consoles (TLS2 manual): envelope, checksum, float format and 15 function codes, byte level; TCP on port 17040, Franklin profile on 8001 |
| Controller, dispensers, payment terminal | behaviour model on the open contract in contracts/v1; no vendor protocol is copied, because none is public |
| Vendor facts (ports, serial parameters, device inventories) | carried as data with citations in profiles/ and the generated faithfulness matrix |

The device simulators make no outbound connection (the recorder proxy
is the only exception, and it is operator-driven). Device interfaces
and the control plane are separate listeners; no control-plane
operation is reachable from a device interface (device-port action
types are separate from control-plane endpoints).

## Quick start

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

## Legal

Apache-2.0. Vendor names describe what a profile documents; no
affiliation, endorsement or certification, and no vendor document is
reproduced. See NOTICE. No regulated measurement is claimed.
