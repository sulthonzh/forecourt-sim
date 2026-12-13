# forecourt-sim Python client

A standard-library-only client for the forecourt-sim controller
contract and the HTTP control plane.

## Install

No install step is needed: copy this directory into your project or
add it to `sys.path`. (A packaged `pip install .` may come later; the
client has zero dependencies.)

## Usage

    from forecourt_sim import ControllerClient, ControlClient

    with ControllerClient("127.0.0.1", 17001) as pos:
        station = pos.get_station()
        pos.authorise("FP1", "cashier-1",
                      preset={"kind": "volume", "volume_ml": 10000},
                      nozzle="FP1.1")
        event = pos.next_event()   # unsolicited event.fp_state and friends

    control = ControlClient("http://127.0.0.1:17100")
    control.advance(20000)         # manual clock mode
    print(control.oracle())

Every request envelope carries `ts` (the schema requires it on every
envelope); the client sends its own wall clock in UTC. Controller
errors raise `ForecourtError` with the wire error code: a response
with `ok: false` carries the body's error code, an unanswered request
the `timeout` code and a closed connection the `closed` code.
`ControlClient` raises `ForecourtError` for non-2xx answers too: the
body's wire error code when the answer carries the contract error
shape, `http_<status>` otherwise, `network` when the connection
itself fails and `timeout` when no answer arrives within the control
deadline. The control plane is QA only: it has no authentication and
must never be exposed beyond the host.
