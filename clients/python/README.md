# forecourt-sim Python client

A standard-library-only client for the forecourt-sim controller
contract and the HTTP control plane. Requires Python 3.10+ (the
signatures use PEP 604 unions).

## Install

No install step is needed: copy the `forecourt_sim` package directory
(`clients/python/forecourt_sim` in this repository) into your project,
or put `clients/python` on `sys.path`. (A packaged `pip install .`
may come later; the client has zero dependencies.)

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

## Deadlines

Both clients bound every exchange with one deadline, five seconds by
default, tuned with the `timeout` constructor argument on either
client (`ControllerClient("127.0.0.1", 17001, timeout=15.0)`,
`ControlClient("http://127.0.0.1:17100", timeout=15.0)`).
`ControllerClient.request()` enforces an absolute per-request
deadline: a station that keeps broadcasting events cannot extend it,
an unanswered request raises the `timeout` code naming the request,
the connection is closed and every later call raises the `closed`
code. `next_event()` and `ControlClient` bound each read with the
same value.

## Events

Events are a pull queue, not callbacks: `next_event()` blocks for the
next unsolicited event envelope (events that arrived while a request
was pending answer first) and `take_events()` drains the queue
without blocking.

## Tests

Run the suite the way CI runs it (`make clients` runs the Python and
TypeScript suites in pinned containers):

    tar -c --exclude .git --exclude .DS_Store --exclude bin --exclude node_modules . | \
      docker run -i --rm python:3.15-bookworm sh -c \
      'mkdir -p /w && tar -x -C /w && cd /w/clients/python && \
       python -m unittest discover -s tests -t . -v'

## Thread safety

A client instance holds one buffered reader and one event queue and
takes no lock: it is not thread-safe. Use each client from a single
thread.
