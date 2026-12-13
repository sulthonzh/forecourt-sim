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

    const pos = await new ControllerClient("127.0.0.1", 17001).connect();
    const station = await pos.getStation();
    await pos.authorise("FP1", "cashier-1", { kind: "volume", volume_ml: 10000 });

    pos.onEvent((env) => {
      if (env.type === "event.transaction") {
        console.log(env.data.volume_ml, "mL for", env.data.amount_minor, "IDR");
      }
    });

    await pos.close();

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

## Tests

    npm ci && npm test

The suite runs a stub controller over a real socket and a silent
server that must be abandoned by the deadline.
