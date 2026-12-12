import test from "node:test";
import assert from "node:assert";
import net from "node:net";
import { ControllerClient, ControlClient, ForecourtError } from "../dist/index.js";

function startStub() {
  const server = net.createServer((conn) => {
    let count = 0;
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        count += 1;
        if (count === 1) {
          // assert the request shape: version, type, id and the
          // schema required ts on every envelope
          assert.equal(req.v, 1);
          assert.equal(req.type, "request.get_station");
          assert.ok(req.id);
          assert.ok(req.ts, "every request envelope must carry ts");
          const station = {
            station_id: "stn-01",
            currency: "IDR",
            fuelling_points: [{ id: "FP1" }],
          };
          conn.write(JSON.stringify({
            v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
            data: { ok: true, result: station },
          }) + "\n");
          conn.write(JSON.stringify({
            v: 1, type: "event.qris_status", seq: 1, ts: "2027-01-01T00:00:02.000Z",
            data: { reference: "pay-1", state: "settled", amount_minor: 50000 },
          }) + "\n");
        } else if (count === 2) {
          // the authorise the schema allows: no user_id at all
          assert.equal(req.type, "request.authorise");
          assert.equal(req.data.fuelling_point, "FP1");
          assert.equal("user_id" in req.data, false);
          assert.ok(req.data.preset);
          conn.write(JSON.stringify({
            v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:03.000Z",
            data: { ok: true, result: { authorised: true } },
          }) + "\n");
        } else {
          conn.write(JSON.stringify({
            v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:03.000Z",
            data: { ok: false, error: { code: "unknown_type", message: "no" } },
          }) + "\n");
        }
        nl = buffer.indexOf("\n");
      }
    });
  });
  return new Promise((resolve) => {
    server.listen(0, "127.0.0.1", () => resolve(server));
  });
}

test("stub exchange", async () => {
  const server = await startStub();
  const port = server.address().port;
  const client = new ControllerClient("127.0.0.1", port);
  await client.connect();
  const events = [];
  client.onEvent((env) => events.push(env));
  try {
    const station = await client.getStation();
    assert.equal(station.station_id, "stn-01");
    assert.equal(station.currency, "IDR");

    // the event arrived in the same segment as the response; give the
    // socket callbacks their turn
    await new Promise((r) => setTimeout(r, 100));
    assert.equal(events.length, 1);
    assert.equal(events[0].type, "event.qris_status");
    assert.equal(events[0].data.state, "settled");

    const ok = await client.authorise("FP1");
    assert.equal(ok.authorised, true);

    await assert.rejects(
      () => client.request("bogus_thing", {}),
      (err) => err instanceof ForecourtError && err.code === "unknown_type",
    );
  } finally {
    client.close();
    server.close();
  }
});

test("the control client fails fast when the plane never answers", async () => {
  // a plane that accepts the connection and then stays silent: no
  // status line, no headers, nothing
  const silent = net.createServer((conn) => {
    conn.resume();
  });
  await new Promise((resolve) => silent.listen(0, "127.0.0.1", resolve));
  const client = new ControlClient(`http://127.0.0.1:${silent.address().port}`, {
    timeoutMs: 150,
  });
  let watchdog;
  const failure = await Promise.race([
    client.health().then(
      () => null,
      (err) => err,
    ),
    new Promise((resolve) => {
      watchdog = setTimeout(
        () => resolve(new Error("the client hung: it applied no deadline")),
        2000,
      );
    }),
  ]);
  clearTimeout(watchdog);
  silent.close();
  assert.ok(failure instanceof Error, "health() must reject when the plane never answers");
  assert.match(failure.message, /timed out after 150 ms/);
});

test("the controller client applies its deadline to a silent station", async () => {
  // a station that accepts the connection and then never answers
  const silent = net.createServer((conn) => {
    conn.resume();
  });
  await new Promise((resolve) => silent.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", silent.address().port, 150);
  let watchdog;
  const failure = await Promise.race([
    client.connect().then(() => client.getStation()).then(
      () => null,
      (err) => err,
    ),
    new Promise((resolve) => {
      watchdog = setTimeout(
        () => resolve(new Error("the client hung: it applied no deadline")),
        2000,
      );
    }),
  ]);
  clearTimeout(watchdog);
  client.close();
  silent.close();
  assert.ok(failure instanceof ForecourtError, "getStation() must reject when the station never answers");
  assert.equal(failure.code, "timeout");
});

test("controller client default deadline is 5000 ms", () => {
  const c = new ControllerClient("127.0.0.1", 1);
  assert.equal(c.timeoutMs, 5000);
});

test("control client default deadline is 5000 ms", () => {
  const c = new ControlClient("http://127.0.0.1:1");
  assert.equal(c.timeoutMs, 5000);
});
