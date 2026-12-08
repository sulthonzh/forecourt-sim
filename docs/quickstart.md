# Quick start

Three ways to run a virtual station, then two probes that show the
wire. Every listener binds 127.0.0.1 unless told otherwise; the
control plane has no authentication and must never be exposed beyond
the host.

## 1. Docker one-liner

    docker run --rm -p 127.0.0.1:17001:17001 -p 127.0.0.1:17100:17100 forecourt-sim

A station with four fuelling points, three tanks, IDR prices, running
the golden scenario. The ports publish on the loopback interface only,
because the control plane has no authentication. The compose file maps
all ports on the host's loopback interface only, but `docker run -P` or
`-p 17100:17100` exposes the unauthenticated control plane on every
host interface.

## 2. Compose

    make compose-up
    curl -s http://127.0.0.1:17100/healthz
    make compose-down

`make compose-up` builds the image on the engine and starts the
station with every device listener plus the control plane; the
transcript and the ledger land in the `forecourt-sim_sim-data` volume.
The make targets run the toolchains in containers on your Docker
engine; set `ENGINE=<context>` when your Docker context is not the
default.

## 3. Build the binary and run it

    make build
    ./bin/forecourt-sim station --clock-mode manual

The binary has no dependencies; the flags are documented by
`./bin/forecourt-sim` with no arguments.

## Probe the controller port

One envelope, straight from bash:

    exec 3<>/dev/tcp/127.0.0.1/17001
    printf '{"v":1,"type":"request.get_station","id":"s1","ts":"2027-01-01T00:00:00Z","data":{}}\n' >&3
    timeout 5 head -c 300 <&3

The answer is a response envelope whose result is the station
document.

## Sell fuel from Python

Ten lines with the standard library only:

    from forecourt_sim import ControllerClient, ControlClient

    with ControllerClient("127.0.0.1", 17001) as pos:
        print(pos.get_station()["name"])
        print(pos.authorise("FP1", "cashier-1",
                            preset={"kind": "volume", "volume_ml": 10000},
                            nozzle="FP1.1"))
        control = ControlClient("http://127.0.0.1:17100")
        control.action(type="nozzle_up", fuelling_point="FP1")
        control.advance(20000)          # manual clock mode
        while True:
            event = pos.next_event()
            if event.type == "event.transaction":
                print(event.data["volume_ml"], "mL for",
                      event.data["amount_minor"], "IDR")
                break

## Where to go next

- docs/contract/ for the message reference of every interface
- docs/quickstart clients: clients/python and clients/typescript
- docs/profiles.md and docs/faithfulness-matrix.md for what is
  faithful and what is cited data
- docs/contract/atg.md for the tank gauge listener and the Veeder-Root serial format
