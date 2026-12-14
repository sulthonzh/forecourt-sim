# forecourt-sim TypeScript client

A typed client for the forecourt-sim controller contract and the HTTP
control plane. Node >= 22, no runtime dependencies.

## Install

Build it and consume the compiled output:

    cd clients/typescript
    npm ci
    npm run build     # writes dist/

Then import from `dist/index.js` (or add the directory to your
`tsconfig.json` paths and build it as part of your project).

## Usage

Controller wire (NDJSON over TCP):

    import { ControllerClient, ForecourtError } from "./dist/index.js";

    const pos = new ControllerClient("127.0.0.1", 17001);
    await pos.connect();
    const station = await pos.getStation();
    await pos.authorise("FP1", { userId: "cashier-1", preset: { kind: "volume", volume_ml: 10000 } });

    pos.onEvent((env) => {
      if (env.type === "event.transaction") {
        console.log(env.data.volume_ml, "mL for", env.data.amount_minor, "IDR");
      }
    });

    pos.close();

close() is synchronous: it destroys the socket immediately; pending
requests reject with a closed error.

Every request envelope carries `ts` (the schema requires it); the
client sends its own wall clock in UTC and the station answers in
virtual time. Errors raise `ForecourtError` with the wire error code.
Requests time out after 5 seconds (`new ControllerClient(host, port,
timeoutMs)`).

There is no reconnect by design: when the socket closes (the station
restarts, the network drops) every pending request rejects at once
with `ForecourtError` code `closed` and `onError` handlers hear the
same error. Create a new `ControllerClient` and `connect()` again.
Calling `request()` or `onEvent()` on a closed or never-connected
client raises `closed` as well, and `connect()` itself carries the
same deadline as the requests. A late response that matches no
pending request is dropped: it never leaks into the event stream.

Control plane (HTTP, QA only, no authentication, loopback):

    import { ControlClient } from "./dist/index.js";

    const control = new ControlClient("http://127.0.0.1:17100");
    const clock = await control.advance(20000);   // manual clock mode
    const oracle = await control.oracle();
    await control.action({ type: "nozzle_up", fuelling_point: "FP1" });

A control request that the plane never answers is abandoned after 5
seconds and rejects with a `timed out after N ms` error:
`new ControlClient(base, { timeoutMs: 15000 })` changes the deadline.

## Coverage

The client wraps 6 of the 10 controller request types (get_station,
authorise, stop, clear, set_price, get_totals) and 9 of the 16
control endpoints. The schema names more request types than the
client wraps (get_fp, preset, lock, unlock and the
nozzle_up/nozzle_down switches); everything unwrapped stays
reachable: on the controller wire the generic `request(method,
data)` escape reaches every request type the schema names; on the
control plane the public `call(method, path, body)` escape reaches
every endpoint, with the named methods above as the convenient
surface. Method-surface completion is a recorded wontfix; this
section is the boundary.

Two station behaviors are easy to misread:

- a controller frame over 1 MiB is counted and silently dropped by
  the station (no answer, no error), so the request dies at the
  client's own deadline looking like a timeout;
- a rate-limited control request answers HTTP 429 with a Retry-After
  header; the client surfaces it as a `ControlError` carrying
  `status` 429 and `retryAfterMs` in milliseconds, not as a timeout.
- the frame cap counts characters (code units), not bytes; the ASCII
  protocol boundary is pinned by tests, and the station's byte cap is
  the enforcement authority.

## Tests

    npm ci && npm test

The suite runs a stub controller over a real socket and a silent
server that must be abandoned by the deadline.

## Multiple connections

The station broadcasts every event to every controller connection: a
second client sees your fuelling points' events too, and you see
theirs. A multi-lane POS must filter by fuelling_point (price-changed
and alarm events carry no fuelling_point and do not pass the filter):

    pos.onEvent((env) => {
      if (env.data && env.data.fuelling_point === "FP1") {
        handle(env);
      }
    });
