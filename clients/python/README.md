# forecourt-sim Python client

A standard-library-only client for the forecourt-sim controller
contract and the HTTP control plane. Requires Python 3.10+ (the
signatures use PEP 604 unions).

## Install

No install step is needed: copy the `forecourt_sim` package directory
(`clients/python/forecourt_sim` in this repository) into your project,
or put `clients/python` on `sys.path`. `pip install .` also works
(the pyproject.toml here builds a `forecourt_sim` wheel); the client
has zero runtime dependencies.

## Usage

    from forecourt_sim import ControllerClient, ControlClient

    with ControllerClient("127.0.0.1", 17001) as pos:
        station = pos.get_station()
        pos.authorise("FP1", user_id="cashier-1",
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

## Coverage

The named methods cover 6 of the 10 controller request rows
(get_station, authorise, stop, clear, set_price, get_totals) and 9 of
the 16 control-plane endpoint rows. The rest of the contract is one
call away: `ControllerClient.request(type, data)` speaks any
controller request and `ControlClient.call(method, path, body)` any
control operation. Both are full-contract paths and raise
`ForecourtError` exactly like the named methods. The boundary is
documented here on purpose: it is not grown method by method.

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
same value. A `timeout` from `next_event()` means no event arrived
within the socket timeout: expected on a quiet station, poll again;
after a network fault, reconnect.

## The frame cap

A frame over 1 MiB is counted and silently dropped by the station
(no answer, no error). The cap counts characters (code units), not
bytes; the ASCII protocol boundary is pinned by tests, and the
station's byte cap is the enforcement authority.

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

## Smoke test

From `clients/python`, `python live_exchange.py [host] [port]` runs
one authorise, one get_totals and one broadcast event against a live
station.

## Thread safety

A client instance holds one buffered reader and one event queue and
takes no lock: it is not thread-safe. Use each client from a single
thread.

## Multiple connections

The station broadcasts every event to every controller connection: a
second client sees your fuelling points' events too, and you see
theirs. A multi-lane POS must filter by fuelling_point (price-changed
and alarm events carry no fuelling_point and do not pass the filter):

    while True:
        env = pos.next_event()
        if env.data and env.data.get("fuelling_point") == "FP1":
            handle(env)
