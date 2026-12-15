# SPDX-License-Identifier: Apache-2.0
"""tools/compose-e2e/probe.py: the Python side of the compose
front-door gate. Standard library only. It runs inside
python:3.15-bookworm with --network host (the compose ports publish
on the engine host's loopback), fed on stdin so no host path is
mounted:

    docker run --rm --network host -i python:3.15-bookworm python3 - \
        < tools/compose-e2e/probe.py sale

Subcommands:
  healthz        poll GET /healthz until it answers {"ok":true} (30 s)
  advance_reject POST /clock advance_ms must answer 400 bad_request
                 (the compose station runs the real clock; the wall
                 driver owns the clock)
  sale           one full sale on the scenario-free station: the
                 transaction must be attributed to this driver
                 (user_id) and start no earlier than the virtual now
                 read just before the authorise
  volume_owner   stat /d and /d/transcript.ndjson: both owned by
                 65534 (requires -v $VOL:/d)
"""

import json
import socket
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone

CONTROL = "http://127.0.0.1:17100"
FCC_HOST, FCC_PORT = "127.0.0.1", 17001
DRIVER = "e2e-driver"


def fail(msg):
    print("probe FAIL:", msg, file=sys.stderr)
    sys.exit(1)


def http(method, path, body=None):
    data = None if body is None else json.dumps(body).encode("utf-8")
    req = urllib.request.Request(
        CONTROL + path, data=data, method=method,
        headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        # a non-JSON error body (a proxy page, an engine hiccup)
        # must fail clean, not traceback: hand back an empty body
        try:
            return e.code, json.loads(e.read().decode("utf-8"))
        except ValueError:
            return e.code, {}


def healthz():
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        try:
            status, body = http("GET", "/healthz")
            if status == 200 and body.get("ok") is True:
                print("healthz ok")
                return
        except OSError:
            pass
        time.sleep(0.5)
    fail("healthz did not answer within 30 s")


def advance_reject():
    status, body = http("POST", "/clock", {"advance_ms": 20000})
    err = (body or {}).get("error", {})
    if status != 400 or err.get("code") != "bad_request":
        fail("advance in real mode: want 400 bad_request, got %d %s"
             % (status, body))
    print("advance rejected:", err.get("message"))


def volume_owner():
    import os
    st = os.stat("/d")
    print("volume /d: uid=%d gid=%d" % (st.st_uid, st.st_gid))
    try:
        fs = os.stat("/d/transcript.ndjson")
        print("transcript.ndjson: uid=%d gid=%d" % (fs.st_uid, fs.st_gid))
        ok = (st.st_uid == 65534 and st.st_gid == 65534
              and fs.st_uid == 65534 and fs.st_gid == 65534)
    except FileNotFoundError:
        print("transcript.ndjson: missing")
        ok = False
    if not ok:
        fail("volume /d is not owned by the runtime user, or the station could not write /data")


def ts():
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def parse_ts(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00"))


class Controller:
    """The controller NDJSON wire, spoken directly with the standard
    library: one request per line, the response matched by id, every
    event broadcast queued while a request is pending."""

    def __init__(self, timeout):
        self.sock = socket.create_connection((FCC_HOST, FCC_PORT),
                                             timeout=timeout)
        self.rf = self.sock.makefile("r", encoding="utf-8")
        self.events = []

    def close(self):
        self.rf.close()
        self.sock.close()

    def readline(self):
        try:
            line = self.rf.readline()
        except OSError:
            fail("no answer within the socket timeout")
        if not line:
            fail("the controller closed the connection")
        return line

    def request(self, type_, data):
        rid = "p-" + type_
        env = {"v": 1, "type": "request." + type_, "id": rid,
               "ts": ts(), "data": data}
        self.sock.sendall((json.dumps(env) + "\n").encode("utf-8"))
        while True:
            resp = json.loads(self.readline())
            if resp.get("id") == rid:
                rd = resp.get("data") or {}
                if not rd.get("ok"):
                    fail("request.%s answered: %s" % (type_, rd))
                return rd.get("result") or {}
            self.events.append(resp)

    def wait_event(self, type_):
        while True:
            if self.events:
                env = self.events.pop(0)
            else:
                env = json.loads(self.readline())
            if env.get("type") == type_:
                return env


def sale():
    status, clock = http("GET", "/clock")
    if status != 200 or clock.get("mode") != "real":
        fail("want a real-clock compose station, got %d %s" % (status, clock))
    pre_now = clock["now"]
    print("pre-authorise now:", pre_now)
    c = Controller(90.0)
    try:
        station = c.request("get_station", {})
        print("station:", station.get("name"))
        res = c.request("authorise", {
            "fuelling_point": "FP1", "nozzle": "FP1.1", "user_id": DRIVER,
            "preset": {"kind": "volume", "volume_ml": 10000}})
        print("authorise:", res)
        status, body = http("POST", "/actions",
                            {"type": "nozzle_up", "fuelling_point": "FP1"})
        if status != 200 or not body.get("accepted"):
            fail("nozzle_up: %d %s" % (status, body))
        print("nozzle_up accepted")
        txn = (c.wait_event("event.transaction").get("data")) or {}
        print("transaction:", txn.get("volume_ml"), "mL for",
              txn.get("amount_minor"), "IDR")
        if txn.get("user_id") != DRIVER:
            fail("transaction user_id %r, want %r (driver attribution)"
                 % (txn.get("user_id"), DRIVER))
        if parse_ts(txn.get("ts_start")) < parse_ts(pre_now):
            fail("ts_start %s is before the pre-authorise now %s"
                 % (txn.get("ts_start"), pre_now))
        res = c.request("clear", {"fuelling_point": "FP1"})
        print("clear:", res)
    finally:
        c.close()
    print("sale ok: fully attributed to", DRIVER)


def main():
    if len(sys.argv) != 2:
        fail("usage: probe.py healthz|advance_reject|sale|volume_owner")
    cmd = sys.argv[1]
    if cmd == "healthz":
        healthz()
    elif cmd == "advance_reject":
        advance_reject()
    elif cmd == "sale":
        sale()
    elif cmd == "volume_owner":
        volume_owner()
    else:
        fail("unknown subcommand: " + cmd)


main()
