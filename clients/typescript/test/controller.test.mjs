// SPDX-License-Identifier: Apache-2.0
import test from "node:test";
import assert from "node:assert";
import net from "node:net";
import { ControllerClient, ControlClient, ForecourtError, TimeoutError } from "../dist/index.js";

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
          // event.qris_status: a deliberate forward-compat pass-through probe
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
  assert.ok(failure instanceof TimeoutError, "health() must reject when the plane never answers");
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
  assert.ok(failure instanceof TimeoutError, "getStation() must reject when the station never answers");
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

test("a malformed frame raises a typed error and the client answers the next valid frame", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    // the station's first write is garbage (a truncated proxy frame)
    conn.write("not json\n");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        const result = req.type === "request.get_station"
          ? { station_id: "stn-01" }
          : { accepted: true };
        conn.write(JSON.stringify({
          v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
          data: { ok: true, result },
        }) + "\n");
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  // subscribe before connect: the poison may arrive with the handshake
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  try {
    const station = await client.getStation();
    assert.equal(station.station_id, "stn-01");
    assert.equal(errors.length, 1);
    assert.ok(errors[0] instanceof ForecourtError);
    assert.equal(errors[0].code, "malformed_frame");
    assert.ok(errors[0].message.includes("not json"));
  } finally {
    client.close();
    server.close();
  }
});

test("a frame split across two writes is buffered and a trailing poison line is drained", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        const result = req.type === "request.get_station"
          ? { station_id: "stn-01" }
          : { accepted: true };
        const head = JSON.stringify({
          v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
          data: { ok: true, result },
        });
        if (req.type === "request.get_station") {
          // split the response across two TCP writes and trail a
          // poison line onto the second write
          conn.write(head.slice(0, 40));
          setTimeout(() => conn.write(head.slice(40) + "\nnot json\n"), 20);
        } else {
          conn.write(head + "\n");
        }
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  try {
    const station = await client.getStation();
    assert.equal(station.station_id, "stn-01");
    // give the second write (rest of the frame plus the poison) its
    // turn on the socket
    await new Promise((r) => setTimeout(r, 100));
    assert.equal(errors.length, 1);
    assert.equal(errors[0].code, "malformed_frame");
    // the client answers the next valid request after the poison
    const ok = await client.authorise("FP1");
    assert.equal(ok.accepted, true);
  } finally {
    client.close();
    server.close();
  }
});

test("a throwing listener is routed to onError and the other listeners still run", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        conn.write(JSON.stringify({
          v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
          data: { ok: true, result: { station_id: "stn-01" } },
        }) + "\n");
        conn.write(JSON.stringify({
          v: 1, type: "event.alarm", seq: 1, ts: "2027-01-01T00:00:02.000Z",
          data: { code: "tank_low", severity: "warning" },
        }) + "\n");
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  const seen = [];
  client.onEvent(() => {
    throw new Error("listener boom");
  });
  client.onEvent((env) => seen.push(env));
  try {
    await client.getStation();
    await new Promise((r) => setTimeout(r, 100));
    assert.equal(seen.length, 1);
    assert.equal(seen[0].type, "event.alarm");
    assert.equal(errors.length, 1);
    assert.equal(errors[0].message, "listener boom");
    // the client is alive: the next request works
    const station = await client.getStation();
    assert.equal(station.station_id, "stn-01");
  } finally {
    client.close();
    server.close();
  }
});

test("a station that destroys the socket mid-request fails the request fast as closed", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    // destroy as soon as the request arrives: the connection is
    // accepted and the request drained first, so the client sees a
    // clean close, never a reset race
    conn.on("data", () => conn.destroy());
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  const pendingRequest = client.getStation().then(
    () => null,
    (err) => err,
  );
  let watchdog;
  const failure = await Promise.race([
    pendingRequest,
    new Promise((resolve) => {
      watchdog = setTimeout(
        () => resolve(new Error("the client hung: the close was not routed to pending requests")),
        2000,
      );
    }),
  ]);
  clearTimeout(watchdog);
  assert.ok(failure instanceof ForecourtError, "getStation() must reject when the station destroys the socket");
  assert.equal(failure.code, "closed");
  assert.notEqual(failure.code, "timeout");
  assert.ok(errors.length >= 1, "onError must hear the close");
  client.close();
  server.close();
});

test("request and onEvent on a closed client fail fast as closed", async () => {
  const server = net.createServer((conn) => conn.resume());
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  client.close();
  await assert.rejects(
    () => client.getStation(),
    (err) => err instanceof ForecourtError && err.code === "closed",
  );
  await assert.rejects(
    () => client.request("get_totals", { nozzle: "FP1.1" }),
    (err) => err instanceof ForecourtError && err.code === "closed",
  );
  assert.throws(
    () => client.onEvent(() => {}),
    (err) => err instanceof ForecourtError && err.code === "closed",
  );
  server.close();
});

test("connect to a port with no listener fails fast with a typed closed error", async () => {
  // CI-safe connect-deadline probe (the brief's option 1, chosen and
  // stated): the deadline cannot be made to fire on a runner without
  // a network fault injector, so this pins the deterministic half -
  // the failure is fast (watchdog) and typed, never a raw Error and
  // never a hang. Port 1 has no listener in the container (the same
  // precedent as the defaults test).
  const client = new ControllerClient("127.0.0.1", 1);
  let watchdog;
  const failure = await Promise.race([
    client.connect().then(
      () => null,
      (err) => err,
    ),
    new Promise((resolve) => {
      watchdog = setTimeout(
        () => resolve(new Error("the client hung: connect failure was not routed")),
        2000,
      );
    }),
  ]);
  clearTimeout(watchdog);
  assert.ok(failure instanceof ForecourtError, "connect failure must be a ForecourtError");
  assert.equal(failure.code, "closed");
  client.close();
});

test("onEvent returns an unsubscribe that stops the handler", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        conn.write(JSON.stringify({
          v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
          data: { ok: true, result: { station_id: "stn-01" } },
        }) + "\n");
        conn.write(JSON.stringify({
          v: 1, type: "event.alarm", seq: 1, ts: "2027-01-01T00:00:02.000Z",
          data: { code: "tank_low", severity: "warning" },
        }) + "\n");
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  const a = [];
  const b = [];
  const offA = client.onEvent((env) => a.push(env));
  client.onEvent((env) => b.push(env));
  try {
    await client.getStation();
    await new Promise((r) => setTimeout(r, 100));
    assert.equal(a.length, 1);
    assert.equal(b.length, 1);
    offA();
    const station = await client.getStation();
    assert.equal(station.station_id, "stn-01");
    await new Promise((r) => setTimeout(r, 100));
    assert.equal(a.length, 1, "the unsubscribed handler saw no further events");
    assert.equal(b.length, 2);
  } finally {
    client.close();
    server.close();
  }
});

test("a BigInt in the request data rejects as a typed encode error", async () => {
  const server = net.createServer((conn) => conn.resume());
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  try {
    await assert.rejects(
      () => client.request("set_price", { product_id: "DSL", unit_price_minor: 10000n }),
      (err) => err instanceof ForecourtError && err.code === "encode",
    );
  } finally {
    client.close();
    server.close();
  }
});

test("authorise takes an options object and omits empty optional fields from the wire", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        assert.equal(req.type, "request.authorise");
        assert.equal(req.data.fuelling_point, "FP1");
        assert.equal(req.data.preset.kind, "volume");
        assert.equal("user_id" in req.data, false, "an absent userId must not reach the wire");
        assert.equal("nozzle" in req.data, false, "an empty nozzle must not reach the wire");
        conn.write(JSON.stringify({
          v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
          data: { ok: true, result: { accepted: true } },
        }) + "\n");
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  try {
    const ok = await client.authorise("FP1", {
      preset: { kind: "volume", volume_ml: 10000 },
      nozzle: "",
    });
    assert.equal(ok.accepted, true);
  } finally {
    client.close();
    server.close();
  }
});

test("getTotals returns the per-nozzle totalisers", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        assert.equal(req.type, "request.get_totals");
        assert.equal(req.data.nozzle, "FP1.1");
        conn.write(JSON.stringify({
          v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
          data: { ok: true, result: { nozzle: "FP1.1", volume_total_ml: 2000000, amount_total_minor: 20000000 } },
        }) + "\n");
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  try {
    const totals = await client.getTotals("FP1.1");
    assert.equal(totals.volume_total_ml, 2000000);
    assert.equal(totals.amount_total_minor, 20000000);
  } finally {
    client.close();
    server.close();
  }
});

// The frame cap: the py twin's MAX_FRAME semantics mirrored byte for
// byte. The arithmetic is the server's own (internal/server
// TestFrameBoundaryExact): a frame's total counts its newline, the
// largest accepted frame is exactly 1 MiB total, and length past the
// cap with no newline is an oversized frame that fail-stops the
// client (the py twin's _fail_closed).
const MAX_FRAME = 1 << 20;

// responseFrame builds a valid response envelope whose wire size is
// exactly totalLen bytes: the JSON is totalLen - 1 bytes, one byte
// reserved for the newline, the same arithmetic the server's
// TestFrameBoundaryExact pins.
function responseFrame(totalLen) {
  const obj = {
    v: 1, type: "response", id: "1", ts: "2027-01-01T00:00:01.000Z",
    data: { ok: true, result: { station_id: "stn-01", pad: "" } },
  };
  const pad = totalLen - 1 - JSON.stringify(obj).length;
  if (pad < 0) throw new Error(`cannot build a ${totalLen} byte frame`);
  obj.data.result.pad = "a".repeat(pad);
  const wire = JSON.stringify(obj);
  if (wire.length !== totalLen - 1) {
    throw new Error(`built a ${wire.length + 1} byte frame, want ${totalLen}`);
  }
  return wire + "\n";
}

test("an oversized frame with no newline fails the typed frame_too_large error and fail-stops the client", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    // the oversized garbage leaves as soon as the client's request
    // lands: 1 MiB + 64 bytes, no newline anywhere in it
    conn.on("data", () => conn.write("x".repeat(MAX_FRAME + 64)));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port, 300);
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  let watchdog;
  const failure = await Promise.race([
    client.getStation().then(
      () => null,
      (err) => err,
    ),
    new Promise((resolve) => {
      watchdog = setTimeout(
        () => resolve(new Error("the client hung: the oversized frame raised nothing")),
        2000,
      );
    }),
  ]);
  clearTimeout(watchdog);
  try {
    assert.ok(failure instanceof ForecourtError, `the request must fail with the typed frame_too_large error, got ${failure}`);
    assert.equal(failure.code, "frame_too_large");
    // the py twin's message, byte for byte
    assert.equal(failure.message, "frame_too_large: a frame exceeded the 1048576 byte cap");
    assert.ok(errors.length >= 1, "onError must hear the cap");
    assert.equal(errors[0].code, "frame_too_large");
    // fail-stop: the connection is gone, so a later call refuses as
    // closed instead of resuming reads (the py twin's _require_open);
    // the follow-up "closed" onError emission is the socket's close
    // event reporting the teardown the cap performed
    await assert.rejects(
      () => client.getStation(),
      (err) => err instanceof ForecourtError && err.code === "closed",
    );
    assert.throws(
      () => client.onEvent(() => {}),
      (err) => err instanceof ForecourtError && err.code === "closed",
    );
  } finally {
    client.close();
    server.close();
  }
});

test("a frame of exactly the 1 MiB cap is answered (the boundary the server pins)", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        // the answer's wire size is exactly maxFrame: the JSON plus
        // its newline, the largest frame the server accepts
        conn.write(responseFrame(MAX_FRAME));
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  try {
    const station = await client.getStation();
    assert.equal(station.station_id, "stn-01");
    await new Promise((r) => setTimeout(r, 100));
    assert.equal(errors.length, 0, "an at-cap frame must not trip the cap");
  } finally {
    client.close();
    server.close();
  }
});

test("a frame one byte over the cap fails the typed frame_too_large error (the boundary the server pins)", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    let buffer = "";
    conn.on("data", (chunk) => {
      buffer += chunk;
      let nl = buffer.indexOf("\n");
      while (nl !== -1) {
        const req = JSON.parse(buffer.slice(0, nl));
        buffer = buffer.slice(nl + 1);
        conn.write(responseFrame(MAX_FRAME + 1));
        nl = buffer.indexOf("\n");
      }
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  let watchdog;
  const failure = await Promise.race([
    client.getStation().then(
      () => null,
      (err) => err,
    ),
    new Promise((resolve) => {
      watchdog = setTimeout(
        () => resolve(new Error("the client hung: the over-cap frame raised nothing")),
        2000,
      );
    }),
  ]);
  clearTimeout(watchdog);
  try {
    assert.ok(failure instanceof ForecourtError, `the request must fail with the typed frame_too_large error, got ${failure}`);
    assert.equal(failure.code, "frame_too_large");
    // fail-stop: the connection is gone
    await assert.rejects(
      () => client.getStation(),
      (err) => err instanceof ForecourtError && err.code === "closed",
    );
  } finally {
    client.close();
    server.close();
  }
});

test("a valid frame plus an oversized unterminated tail in one write: the valid frame is answered, then frame_too_large fires", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    // one single write: a valid newline-terminated response line,
    // then MAX_FRAME + 64 bytes with no newline anywhere after it
    conn.on("data", () => conn.write(responseFrame(256) + "x".repeat(MAX_FRAME + 64)));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port, 300);
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  // the valid frame must resolve BEFORE the cap fires
  const station = await client.getStation();
  assert.equal(station.station_id, "stn-01");
  let watchdog;
  const tooLarge = await Promise.race([
    new Promise((resolve) => {
      const poll = setInterval(() => {
        const hit = errors.find((err) => err.code === "frame_too_large");
        if (hit) {
          clearInterval(poll);
          resolve(hit);
        }
      }, 20);
      watchdog = setTimeout(() => {
        clearInterval(poll);
        resolve(null);
      }, 2000);
    }),
  ]);
  clearTimeout(watchdog);
  try {
    assert.ok(tooLarge instanceof ForecourtError, `the oversized tail must raise the typed frame_too_large error after the valid frame is answered, got ${tooLarge}`);
    assert.equal(tooLarge.code, "frame_too_large");
    // fail-stop: the connection is gone after the cap fired
    await assert.rejects(
      () => client.getStation(),
      (err) => err instanceof ForecourtError && err.code === "closed",
    );
  } finally {
    client.close();
    server.close();
  }
});

test("a station that destroys the socket mid-request prefixes the closed code exactly once", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    conn.on("data", () => conn.destroy());
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  const failure = await client.getStation().then(
    () => null,
    (err) => err,
  );
  client.close();
  server.close();
  assert.ok(failure instanceof ForecourtError, "getStation() must reject when the station destroys the socket");
  assert.equal(failure.code, "closed");
  assert.ok(!failure.message.startsWith("closed: closed:"),
    `the closed prefix must appear exactly once, got ${failure.message}`);
});

test("a literal JSON null frame is a malformed frame, not a crash: the client raises the typed error and answers the next valid frame", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    conn.on("data", (chunk) => {
      const req = JSON.parse(chunk);
      // JSON.parse("null") is null, not a throw: a non-object frame
      // must be a typed malformed_frame like unparseable text
      conn.write("null\n");
      conn.write(JSON.stringify({
        v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
        data: { ok: true, result: { station_id: "stn-01" } },
      }) + "\n");
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  const errors = [];
  client.onError((err) => errors.push(err));
  await client.connect();
  let watchdog;
  const result = await Promise.race([
    client.getStation(),
    new Promise((resolve) => {
      watchdog = setTimeout(
        () => resolve(new Error("the client hung: the null frame took down the data handler")),
        2000,
      );
    }),
  ]);
  clearTimeout(watchdog);
  client.close();
  server.close();
  assert.ok(!(result instanceof Error), `getStation must resolve after a null frame, got ${result}`);
  assert.ok(errors.some((e) => e.code === "malformed_frame"),
    "the null frame must raise a typed malformed_frame error");
});

test("an explicit empty preset reaches the wire as an empty object", async () => {
  const server = net.createServer((conn) => {
    conn.setEncoding("utf8");
    conn.on("data", (chunk) => {
      const req = JSON.parse(chunk);
      assert.equal(req.type, "request.authorise");
      assert.deepEqual(req.data.preset, {}, "an explicit empty preset must reach the wire verbatim, not the kind:none default");
      conn.write(JSON.stringify({
        v: 1, type: "response", id: req.id, ts: "2027-01-01T00:00:01.000Z",
        data: { ok: true, result: { accepted: true } },
      }) + "\n");
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const client = new ControllerClient("127.0.0.1", server.address().port);
  await client.connect();
  try {
    const ok = await client.authorise("FP1", { preset: {} });
    assert.equal(ok.accepted, true);
  } finally {
    client.close();
    server.close();
  }
});
