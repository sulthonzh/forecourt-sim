// SPDX-License-Identifier: Apache-2.0
import test from "node:test";
import assert from "node:assert";
import net from "node:net";
import http from "node:http";
import { ControlClient, ControlError, TimeoutError } from "../dist/index.js";

function startControlStub(handler) {
  const server = http.createServer(handler);
  return new Promise((resolve) => server.listen(0, "127.0.0.1", () => resolve(server)));
}

test("a non-ok contract error body surfaces as an instanceof ControlError", async () => {
  const server = await startControlStub((req, res) => {
    res.writeHead(400, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ error: { code: "bad_request", message: "no such thing" } }));
  });
  const client = new ControlClient(`http://127.0.0.1:${server.address().port}`);
  try {
    const err = await client.health().then(
      () => null,
      (e) => e,
    );
    assert.ok(err instanceof ControlError, "the error must be instanceof ControlError");
    assert.equal(err.status, 400);
    assert.equal(err.code, "bad_request");
    assert.ok(err.message.includes("no such thing"));
  } finally {
    server.close();
  }
});

test("a non-ok non-JSON body keeps the status and carries the snippet", async () => {
  const server = await startControlStub((req, res) => {
    res.writeHead(502, { "Content-Type": "text/html" });
    res.end("<html><body>bad gateway</body></html>");
  });
  const client = new ControlClient(`http://127.0.0.1:${server.address().port}`);
  try {
    const err = await client.clock().then(
      () => null,
      (e) => e,
    );
    assert.ok(err instanceof ControlError);
    assert.equal(err.status, 502);
    assert.equal(err.code, "http_502");
    assert.ok(err.message.includes("bad gateway"), "the body snippet must land in the message");
  } finally {
    server.close();
  }
});

test("a control timeout is a TimeoutError with the deadline attached", async () => {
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
  assert.ok(failure instanceof TimeoutError, "the timeout must be the one exported TimeoutError");
  assert.equal(failure.code, "timeout");
  assert.equal(failure.deadlineMs, 150);
});

test("a 429 with Retry-After surfaces retryAfterMs", async () => {
  const server = await startControlStub((req, res) => {
    res.writeHead(429, { "Content-Type": "application/json", "Retry-After": "3" });
    res.end(JSON.stringify({ error: { code: "rate_limited", message: "slow down" } }));
  });
  const client = new ControlClient(`http://127.0.0.1:${server.address().port}`);
  try {
    const err = await client.devices().then(
      () => null,
      (e) => e,
    );
    assert.ok(err instanceof ControlError);
    assert.equal(err.status, 429);
    assert.equal(err.code, "rate_limited");
    assert.equal(err.retryAfterMs, 3000);
  } finally {
    server.close();
  }
});

test("a refused connection is classified as a ControlError with status 0", async () => {
  const client = new ControlClient("http://127.0.0.1:1");
  const err = await client.health().then(
    () => null,
    (e) => e,
  );
  assert.ok(err instanceof ControlError);
  assert.equal(err.status, 0);
  assert.equal(err.code, "network");
});

test("a 2xx answer with a non-JSON body rejects as a typed invalid_response", async () => {
  const server = await startControlStub((req, res) => {
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end("not json at all");
  });
  const client = new ControlClient(`http://127.0.0.1:${server.address().port}`);
  try {
    const err = await client.health().then(
      () => null,
      (e) => e,
    );
    assert.ok(err instanceof ControlError, "a 2xx non-JSON answer must reject, never resolve undefined");
    assert.equal(err.status, 200);
    assert.equal(err.code, "invalid_response");
    assert.ok(err.message.includes("not json"), "the body snippet must land in the message");
  } finally {
    server.close();
  }
});

test("a 2xx answer with an empty body resolves undefined", async () => {
  const server = await startControlStub((req, res) => {
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end();
  });
  const client = new ControlClient(`http://127.0.0.1:${server.address().port}`);
  try {
    const result = await client.health();
    assert.equal(result, undefined);
  } finally {
    server.close();
  }
});

test("a 429 with an empty Retry-After header surfaces retryAfterMs as undefined, not zero", async () => {
  const server = await startControlStub((req, res) => {
    res.writeHead(429, { "Content-Type": "application/json", "Retry-After": "" });
    res.end(JSON.stringify({ error: { code: "rate_limited", message: "slow down" } }));
  });
  const client = new ControlClient(`http://127.0.0.1:${server.address().port}`);
  try {
    const err = await client.devices().then(
      () => null,
      (e) => e,
    );
    assert.ok(err instanceof ControlError);
    assert.equal(err.status, 429);
    assert.equal(err.retryAfterMs, undefined, "an empty Retry-After must not fake a zero-millisecond retry hint");
  } finally {
    server.close();
  }
});
