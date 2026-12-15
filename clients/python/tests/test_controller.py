# SPDX-License-Identifier: Apache-2.0
import http.server
import json
import os
import socket
import struct
import threading
import time
import unittest

from forecourt_sim import (ControlClient, ControllerClient, Envelope,
                           ForecourtError)


class StubServer:
    """A threaded NDJSON server asserting the request shape and
    replying with a fixed response, then a QRIS-style event."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        self.saw_request: dict = {}
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        rfile = conn.makefile("r", encoding="utf-8")
        first = json.loads(rfile.readline())
        self.saw_request = first
        station = {"station_id": "stn-01", "currency": "IDR",
                   "fuelling_points": [{"id": "FP1"}]}
        resp = {"v": 1, "type": "response", "id": first.get("id"),
                "ts": "2027-01-01T00:00:01.000Z",
                "data": {"ok": True, "result": station}}
        conn.sendall((json.dumps(resp) + "\n").encode())
        # event.qris_status: a deliberate forward-compat pass-through probe
        event = {"v": 1, "type": "event.qris_status", "seq": 1,
                 "ts": "2027-01-01T00:00:02.000Z",
                 "data": {"reference": "pay-1", "state": "settled", "amount_minor": 50000}}
        conn.sendall((json.dumps(event) + "\n").encode())
        # a second request answered with an error
        second = json.loads(rfile.readline())
        err = {"v": 1, "type": "response", "id": second.get("id"),
               "ts": "2027-01-01T00:00:03.000Z",
               "data": {"ok": False,
                        "error": {"code": "unknown_type", "message": "no"}}}
        conn.sendall((json.dumps(err) + "\n").encode())
        rfile.close()
        conn.close()
        self.sock.close()


class InterleavedServer:
    """A threaded NDJSON server that answers with an unsolicited
    event BEFORE the response to the pending request: the live
    station broadcasts every event to every connection."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        rfile = conn.makefile("r", encoding="utf-8")
        for _ in range(2):
            req = json.loads(rfile.readline())
            event = {"v": 1, "type": "event.fp_state", "seq": 1,
                     "ts": "2027-01-01T00:00:00.500Z",
                     "data": {"fuelling_point": "FP1", "state": "IDLE",
                              "authorised": False, "suspended": False,
                              "transaction_pending": False,
                              "delivered_ml": 0, "amount_minor": 0}}
            conn.sendall((json.dumps(event) + "\n").encode())
            resp = {"v": 1, "type": "response", "id": req.get("id"),
                    "ts": "2027-01-01T00:00:01.000Z",
                    "data": {"ok": True, "result": {"accepted": True}}}
            conn.sendall((json.dumps(resp) + "\n").encode())
        rfile.close()
        conn.close()
        self.sock.close()


class SilentServer:
    """Accepts the connection and never answers: the deadline must
    surface as ForecourtError, not a raw socket.timeout."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        self.conn = None
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        self.conn = conn  # held open, never answered

    def close(self):
        if self.conn:
            self.conn.close()
        self.sock.close()


class ClosingServer:
    """Accepts the connection and closes it at once."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        try:
            # drain the client's request first: closing a socket
            # with unread data sends a reset, not a clean end
            conn.recv(4096)
        except OSError:
            pass
        conn.close()
        self.sock.close()


class TestControllerClient(unittest.TestCase):
    def test_interleaved_event_before_response(self):
        stub = InterleavedServer()
        with ControllerClient("127.0.0.1", stub.port) as client:
            # each request gets an unrelated broadcast event first; the
            # client must queue the event and return the matching
            # response
            result = client.request("authorise", {"fuelling_point": "FP1"})
            self.assertEqual(result, {"accepted": True})
            result = client.request("get_totals", {"nozzle": "FP1.1"})
            self.assertEqual(result, {"accepted": True})
            # next_event prefers the queue before blocking on the socket
            event = client.next_event()
            self.assertEqual(event.type, "event.fp_state")
            # the remaining queued events are readable
            events = client.take_events()
            self.assertEqual(len(events), 1)
            self.assertEqual(events[0].type, "event.fp_state")

    def test_stub_exchange(self):
        stub = StubServer()
        with ControllerClient("127.0.0.1", stub.port) as client:
            station = client.get_station()
            self.assertEqual(station["station_id"], "stn-01")
            # the request shape: version, type, id and the schema
            # required ts on every envelope
            self.assertEqual(stub.saw_request["v"], 1)
            self.assertEqual(stub.saw_request["type"], "request.get_station")
            self.assertTrue(stub.saw_request["id"])
            self.assertTrue(stub.saw_request["ts"])

            event = client.next_event()
            self.assertIsInstance(event, Envelope)
            self.assertEqual(event.type, "event.qris_status")
            self.assertEqual(event.data["state"], "settled")

            with self.assertRaises(ForecourtError) as ctx:
                client.request("bogus_thing", {})
            self.assertEqual(ctx.exception.code, "unknown_type")

    def test_timeout_raises_forecourt_error(self):
        server = SilentServer()
        self.addCleanup(server.close)
        with ControllerClient("127.0.0.1", server.port, timeout=0.3) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
            self.assertEqual(ctx.exception.code, "timeout")

    def test_closed_connection_raises_forecourt_error(self):
        server = ClosingServer()
        with ControllerClient("127.0.0.1", server.port, timeout=1.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
            self.assertEqual(ctx.exception.code, "closed")


class AuthoriseStubServer:
    """Answers request envelopes with an accepted result and records
    each request's data payload. count caps the number of answered
    requests (unlimited by default); every payload is recorded."""

    def __init__(self, count: int | None = None):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        self.payloads = []
        self.count = count
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        rfile = conn.makefile("r", encoding="utf-8")
        try:
            answered = 0
            with conn:
                for line in rfile:
                    if not line.strip():
                        continue
                    env = json.loads(line)
                    self.payloads.append(env.get("data") or {})
                    if self.count is not None and answered >= self.count:
                        continue
                    resp = json.dumps({"v": 1, "type": "response",
                                       "id": env.get("id"),
                                       "ts": "2027-01-01T00:00:01.000Z",
                                       "data": {"ok": True,
                                                "result": {"accepted": True}}})
                    conn.sendall((resp + "\n").encode())
                    answered += 1
        finally:
            rfile.close()
            self.sock.close()

    def close(self):
        self.sock.close()


class TestAuthoriseContract(unittest.TestCase):
    def test_keyword_only_authorise(self):
        stub = AuthoriseStubServer(count=1)
        with ControllerClient("127.0.0.1", stub.port) as client:
            with self.assertRaises(TypeError):
                client.authorise("FP1", "cashier-7")
            client.authorise("FP1", user_id="cashier-7")
        self.assertEqual(stub.payloads[0]["user_id"], "cashier-7")

    def test_explicit_empty_preset_reaches_the_wire(self):
        stub = AuthoriseStubServer()
        with ControllerClient("127.0.0.1", stub.port) as client:
            client.authorise("FP1", preset={})
            client.authorise("FP1")
        self.assertEqual(stub.payloads[0]["preset"], {})
        self.assertEqual(stub.payloads[1]["preset"], {"kind": "none"})

    def test_get_totals_rename(self):
        stub = AuthoriseStubServer()
        with ControllerClient("127.0.0.1", stub.port) as client:
            result = client.get_totals("FP1.1")
            self.assertFalse(hasattr(client, "totals"))
            client.stop("FP1")
        self.assertEqual(result, {"accepted": True})

    def test_next_event_timeout_names_the_poll(self):
        server = SilentServer()
        self.addCleanup(server.close)
        with ControllerClient("127.0.0.1", server.port, timeout=0.3) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.next_event()
            self.assertEqual(ctx.exception.message,
                             "no event within the socket timeout")


class TestEnvelopeSeq(unittest.TestCase):
    def test_seq_round_trip(self):
        line = ('{"v":1,"type":"event.fp_state","seq":7,'
                '"ts":"2027-01-01T00:00:00Z","data":{"fuelling_point":"FP1"}}')
        env = Envelope.decode(line)
        self.assertEqual(env.seq, 7)
        again = json.loads(env.encode())
        self.assertEqual(again["seq"], 7)

    def test_no_seq_stays_absent(self):
        env = Envelope(1, "request.get_station", "1")
        self.assertIsNone(env.seq)
        self.assertNotIn("seq", json.loads(env.encode()))


class TestAuthoriseUserId(unittest.TestCase):
    def test_authorise_user_id_optional(self):
        stub = AuthoriseStubServer()
        with ControllerClient("127.0.0.1", stub.port) as client:
            client.authorise("FP1", user_id="cashier-7")
            # the schema allows an authorise without a user id; the
            # client must omit the key, because an empty string would
            # violate the id schema (minLength 1)
            client.authorise("FP1")
        self.assertEqual(stub.payloads[0]["user_id"], "cashier-7")
        self.assertNotIn("user_id", stub.payloads[1])


@unittest.skipUnless(os.environ.get("FORECOURT_SIM_STATION"), "needs a live station")
class TestLiveStation(unittest.TestCase):
    def test_live_exchange(self):
        host, _, port = os.environ["FORECOURT_SIM_STATION"].partition(":")
        with ControllerClient(host, int(port)) as client:
            station = client.get_station()
            self.assertEqual(station["currency"], "IDR")
            event = client.next_event()
            self.assertTrue(event.type.startswith("event."))


class ControlStub:
    """A threaded http.server stub for the control plane. The script
    maps path to (status, body, content type); status 0 answers
    nothing and closes the connection; a path that is not in the
    script is accepted and held open without an answer."""

    def __init__(self, script: dict):
        self.script = script
        self.never = threading.Event()
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def do_GET(self):
                outer._route(self)

            def do_POST(self):
                length = int(self.headers.get("Content-Length", 0))
                if length:
                    self.rfile.read(length)
                outer._route(self)

            def log_message(self, *args):
                pass

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0),
                                                     Handler)
        self.port = self.httpd.server_address[1]
        threading.Thread(target=self.httpd.serve_forever,
                         daemon=True).start()

    def _route(self, handler):
        entry = self.script.get(handler.path)
        if entry is None:
            # hold the request open: urllib sends Connection: close,
            # so returning without an answer would close the socket at
            # once and the client would see a disconnect instead of
            # its deadline
            self.never.wait(30)
            return
        status, body, content_type = entry
        if status == 0:
            # answer nothing and close: the station's read deadline
            # and its connection shed both close a control connection
            handler.close_connection = True
            return
        payload = body.encode("utf-8")
        handler.send_response(status)
        handler.send_header("Content-Type", content_type)
        handler.send_header("Content-Length", str(len(payload)))
        handler.end_headers()
        handler.wfile.write(payload)

    def close(self):
        self.never.set()
        self.httpd.shutdown()
        self.httpd.server_close()


class ErrorBodyResetServer:
    """Answers 500 headers, then resets the connection with
    SO_LINGER 0 before the body lands: the client's error-body read
    inside the HTTPError arm is the first syscall to see the dead
    wire."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        try:
            conn.recv(4096)
        except OSError:
            pass
        conn.sendall(b"HTTP/1.1 500 Internal Server Error\r\n"
                     b"Content-Type: application/json\r\n"
                     b"Content-Length: 100\r\n\r\n")
        # let the client's header read complete so the reset lands on
        # the error-body read, not the header read (0.5 s: the flake
        # margin survives a loaded runner; still inside timeout=2.0)
        time.sleep(0.5)
        conn.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER,
                        struct.pack("ii", 1, 0))
        conn.close()
        self.sock.close()


class TestControlErrors(unittest.TestCase):
    def test_control_error_body_translates(self):
        stub = ControlStub({"/clock": (
            400, '{"error":{"code":"bad_request","message":"no"}}',
            "application/json")})
        self.addCleanup(stub.close)
        client = ControlClient(f"http://127.0.0.1:{stub.port}")
        with self.assertRaises(ForecourtError) as ctx:
            client.clock()
        self.assertEqual(ctx.exception.code, "bad_request")
        self.assertEqual(ctx.exception.message, "no")

    def test_control_non_json_body_keeps_status(self):
        stub = ControlStub({"/healthz": (
            404, "<html>not json at all</html>", "text/html")})
        self.addCleanup(stub.close)
        client = ControlClient(f"http://127.0.0.1:{stub.port}")
        with self.assertRaises(ForecourtError) as ctx:
            client.health()
        self.assertEqual(ctx.exception.code, "http_404")
        self.assertIn("not json at all", ctx.exception.message)

    def test_control_success_path_unchanged(self):
        stub = ControlStub({"/faults": (
            200, '{"ok":true}', "application/json")})
        self.addCleanup(stub.close)
        client = ControlClient(f"http://127.0.0.1:{stub.port}")
        self.assertEqual(client.set_fault("fcc_mute", True), {"ok": True})

    def test_control_timeout_translates(self):
        # no script entry: /hang is accepted and held open without an
        # answer, so the control deadline fires; this leg pins the
        # translation shape (the deadline value itself is pinned by
        # test_control_timeout_names_the_deadline)
        stub = ControlStub({"/healthz": (
            200, '{"ok":true}', "application/json")})
        self.addCleanup(stub.close)
        client = ControlClient(f"http://127.0.0.1:{stub.port}",
                               timeout=0.3)
        outcome: dict = {}

        def call():
            try:
                client.call("GET", "/hang")
                outcome["value"] = True
            except ForecourtError as err:
                outcome["error"] = err
            except Exception as err:  # the RED shape lands here
                outcome["raw"] = err

        worker = threading.Thread(target=call, daemon=True)
        worker.start()
        worker.join(timeout=10.0)
        if worker.is_alive():
            self.fail("the control call hung past the 10 s watchdog")
        self.assertIn("error", outcome,
                      f"expected ForecourtError, got {outcome}")
        self.assertEqual(outcome["error"].code, "timeout")
        self.assertIn("control request GET /hang",
                      outcome["error"].message)

    def test_control_connection_error_is_network(self):
        client = ControlClient("http://127.0.0.1:1")
        with self.assertRaises(ForecourtError) as ctx:
            client.health()
        self.assertEqual(ctx.exception.code, "network")

    def test_control_shed_connection_is_network(self):
        # status 0: the stub answers nothing and closes, which is what
        # the station's read deadline and its connection shed both do
        stub = ControlStub({"/healthz": (0, "", "")})
        self.addCleanup(stub.close)
        client = ControlClient(f"http://127.0.0.1:{stub.port}")
        with self.assertRaises(ForecourtError) as ctx:
            client.health()
        self.assertEqual(ctx.exception.code, "network")

    def test_control_timeout_names_the_deadline(self):
        stub = ControlStub({})
        self.addCleanup(stub.close)
        client = ControlClient(f"http://127.0.0.1:{stub.port}", timeout=0.3)
        outcome: dict = {}

        def call():
            try:
                client.call("GET", "/hang")
                outcome["value"] = True
            except ForecourtError as err:
                outcome["error"] = err
            except Exception as err:
                outcome["raw"] = err

        worker = threading.Thread(target=call, daemon=True)
        worker.start()
        worker.join(timeout=5.0)
        if worker.is_alive():
            self.fail("the control call hung past the 5 s watchdog")
        self.assertIn("error", outcome,
                      f"expected ForecourtError, got {outcome}")
        self.assertEqual(outcome["error"].code, "timeout")
        self.assertEqual(outcome["error"].message,
                         "control request GET /hang timed out after 0.3s")

    def test_error_body_reset_translates(self):
        # the body read inside the HTTPError arm can itself fail: a
        # reset mid-error-body must surface as ForecourtError code
        # "network", never a raw OSError escaping the handler
        server = ErrorBodyResetServer()
        client = ControlClient(f"http://127.0.0.1:{server.port}",
                               timeout=2.0)
        with self.assertRaises(ForecourtError) as ctx:
            client.health()
        self.assertEqual(ctx.exception.code, "network")


class ChattyServer:
    """Accepts the connection and broadcasts an event every 50 ms
    forever: it never answers a request, so only an absolute deadline
    can end the wait (an idle timeout would reset on every frame)."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        self.stop = threading.Event()
        self.conn = None
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        self.conn = conn
        event = json.dumps(
            {"v": 1, "type": "event.fp_state", "seq": 1,
             "ts": "2027-01-01T00:00:00.500Z",
             "data": {"fuelling_point": "FP1", "state": "IDLE",
                      "authorised": False, "suspended": False,
                      "transaction_pending": False,
                      "delivered_ml": 0, "amount_minor": 0}}) + "\n"
        while not self.stop.is_set():
            try:
                conn.sendall(event.encode())
            except OSError:
                return
            self.stop.wait(0.05)

    def close(self):
        self.stop.set()
        if self.conn:
            self.conn.close()
        self.sock.close()


class PoisonServer:
    """Answers the first request with HALF a frame (no newline), so
    the client's read times out mid-line; a full second later it
    completes the old frame and answers a second request properly. A
    client that resumes reads after the timeout silently consumes the
    old frame as the answer to the second request."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        rfile = conn.makefile("r", encoding="utf-8")
        try:
            first = json.loads(rfile.readline())
            whole = json.dumps({"v": 1, "type": "response",
                                "id": first.get("id"),
                                "ts": "2027-01-01T00:00:01.000Z",
                                "data": {"ok": True, "result": {}}})
            conn.sendall(whole[:len(whole) // 2].encode())
            time.sleep(1.0)  # the client's 0.3 s deadline fires mid-line
            line = rfile.readline()
            if not line:
                # the client closed after its clean fail-stop: nothing
                # more to serve; exit quietly (a daemon thread waking
                # to EOF must not print a traceback)
                return
            second = json.loads(line)
            conn.sendall((whole + "\n").encode())
            resp = {"v": 1, "type": "response", "id": second.get("id"),
                    "ts": "2027-01-01T00:00:02.000Z",
                    "data": {"ok": True, "result": {"accepted": True}}}
            conn.sendall((json.dumps(resp) + "\n").encode())
        finally:
            rfile.close()
            conn.close()
            self.sock.close()


class TestDeadline(unittest.TestCase):
    def test_chatty_station_cannot_defeat_the_deadline(self):
        server = ChattyServer()
        self.addCleanup(server.close)
        client = ControllerClient("127.0.0.1", server.port, timeout=0.5)
        self.addCleanup(client.close)
        outcome: dict = {}

        def call():
            try:
                client.request("get_station")
                outcome["value"] = True
            except ForecourtError as err:
                outcome["error"] = err

        worker = threading.Thread(target=call, daemon=True)
        worker.start()
        worker.join(timeout=5.0)
        if worker.is_alive():
            self.fail("request() hung past the 5 s watchdog: the "
                      "absolute deadline did not fire")
        self.assertIn("error", outcome,
                      f"expected ForecourtError, got {outcome}")
        self.assertEqual(outcome["error"].code, "timeout")
        self.assertEqual(outcome["error"].message,
                         "no response for get_station within 0.5s")

    def test_timeout_fail_stops_the_connection(self):
        server = PoisonServer()
        with ControllerClient("127.0.0.1", server.port, timeout=0.3) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
            self.assertEqual(ctx.exception.message,
                             "no response for get_station within 0.3s")
            # the framing after a mid-line timeout is untrustworthy:
            # the client must refuse later calls instead of resuming
            # reads on a desynced wire
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
            self.assertEqual(ctx.exception.code, "closed")


class FrameServer:
    """Drains one request, then answers with a fixed raw payload and
    closes cleanly."""

    def __init__(self, payload: bytes):
        self.payload = payload
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        try:
            conn.recv(4096)
        except OSError:
            pass
        try:
            conn.sendall(self.payload)
        except OSError:
            pass
        conn.close()
        self.sock.close()


class ResetServer:
    """Accepts, drains the request, then closes with SO_LINGER 0 so
    the peer sees a reset, not a clean end."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        try:
            conn.recv(4096)
        except OSError:
            pass
        conn.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER,
                        struct.pack("ii", 1, 0))
        conn.close()
        self.sock.close()


class ResetAfterAnswerServer:
    """Answers the first request properly, then resets the connection
    with SO_LINGER 0 while the client idles between calls: the RST
    lands after request 1 completed, so the client's next write is
    the first syscall to see the dead wire."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        rfile = conn.makefile("r", encoding="utf-8")
        try:
            req = json.loads(rfile.readline())
            resp = {"v": 1, "type": "response", "id": req.get("id"),
                    "ts": "2027-01-01T00:00:01.000Z",
                    "data": {"ok": True, "result": {"accepted": True}}}
            conn.sendall((json.dumps(resp) + "\n").encode())
            # give the client time to finish request 1 first: a reset
            # sent too early would flush the unread response and fail
            # the request on the read path instead of the write path
            time.sleep(0.2)
        finally:
            rfile.close()
            conn.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER,
                            struct.pack("ii", 1, 0))
            conn.close()
            self.sock.close()


class TestCrashGuards(unittest.TestCase):
    def test_malformed_frame_is_bad_frame(self):
        server = FrameServer(b"{not json\n")
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
        self.assertEqual(ctx.exception.code, "bad_frame")
        self.assertEqual(ctx.exception.message, "{not json")

    def test_blank_line_is_bad_frame(self):
        server = FrameServer(b"\n")
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
        self.assertEqual(ctx.exception.code, "bad_frame")
        self.assertEqual(ctx.exception.message, "empty frame")

    def test_missing_fields_is_bad_frame(self):
        server = FrameServer(b'{"v":1}\n')
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
        self.assertEqual(ctx.exception.code, "bad_frame")
        self.assertEqual(ctx.exception.message, '{"v":1}')

    def test_list_frame_is_bad_frame(self):
        server = FrameServer(b"[1,2]\n")
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
        self.assertEqual(ctx.exception.code, "bad_frame")
        self.assertEqual(ctx.exception.message, "[1,2]")

    def test_invalid_utf8_is_bad_frame(self):
        server = FrameServer(b"\xff\xfe\xfd\n")
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
        self.assertEqual(ctx.exception.code, "bad_frame")
        self.assertEqual(ctx.exception.message, "the frame is not valid UTF-8")

    def test_oversized_frame_fails_stop(self):
        server = FrameServer(b"x" * ((1 << 20) + 64))
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
            self.assertEqual(ctx.exception.code, "frame_too_large")
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
            self.assertEqual(ctx.exception.code, "closed")

    def test_reset_mid_read_is_closed(self):
        server = ResetServer()
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
        self.assertEqual(ctx.exception.code, "closed")

    def test_reset_while_idle_fails_the_next_write_as_closed(self):
        server = ResetAfterAnswerServer()
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            result = client.request("authorise", {"fuelling_point": "FP1"})
            self.assertEqual(result, {"accepted": True})
            # let the reset land while the client idles between calls:
            # _require_open() passes and sendall is the first syscall
            # to see the dead wire
            time.sleep(0.3)
            with self.assertRaises(ForecourtError) as ctx:
                client.request("stop", {"fuelling_point": "FP1"})
            self.assertEqual(ctx.exception.code, "closed")
            # the fail-closed transition is the contract's teeth: the
            # first failed write marked the client closed, so the next
            # call refuses at _require_open without touching the wire
            # (the refusal message, not another wire failure)
            with self.assertRaises(ForecourtError) as ctx:
                client.request("clear", {"fuelling_point": "FP1"})
            self.assertEqual(ctx.exception.code, "closed")
            self.assertEqual(ctx.exception.message, "the client is closed")

    def test_late_response_is_not_queued_as_an_event(self):
        # a hostile station can answer late, for an id nobody waits
        # on: the late frame must be dropped, never queued into the
        # event stream (the TS twin drops it; R18 was TS-scoped)
        server = LateResponseServer()
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            self.assertEqual(client.request("stop", {"fuelling_point": "FP1"}),
                             {"accepted": True})
            events = client.take_events()
            self.assertEqual([e.type for e in events],
                             ["event.qris_status"])

    def test_bad_frame_then_next_request_answers(self):
        # the connection intentionally stays open after a bad frame
        # (fail-stop is reserved for the cap and the deadline): the
        # next request must answer on the same wire, the resumption
        # the TS twin pins as "answers the next valid frame"
        server = BadFrameThenAnswerServer()
        with ControllerClient("127.0.0.1", server.port, timeout=2.0) as client:
            with self.assertRaises(ForecourtError) as ctx:
                client.request("get_station")
            self.assertEqual(ctx.exception.code, "bad_frame")
            self.assertEqual(client.request("stop", {"fuelling_point": "FP1"}),
                             {"accepted": True})


class LateResponseServer:
    """Answers the request with a late response for an id nobody
    waits on, then an event, then the real answer: the late response
    must be dropped, never queued into the event stream."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        rfile = conn.makefile("r", encoding="utf-8")
        first = json.loads(rfile.readline())
        late = {"v": 1, "type": "response", "id": "9999",
                "ts": "2027-01-01T00:00:01.000Z",
                "data": {"ok": True, "result": {}}}
        conn.sendall((json.dumps(late) + "\n").encode())
        event = {"v": 1, "type": "event.qris_status", "seq": 1,
                 "ts": "2027-01-01T00:00:02.000Z",
                 "data": {"reference": "pay-1", "state": "settled",
                          "amount_minor": 50000}}
        conn.sendall((json.dumps(event) + "\n").encode())
        resp = {"v": 1, "type": "response", "id": first["id"],
                "ts": "2027-01-01T00:00:03.000Z",
                "data": {"ok": True, "result": {"accepted": True}}}
        conn.sendall((json.dumps(resp) + "\n").encode())
        conn.close()
        self.sock.close()


class BadFrameThenAnswerServer:
    """Answers the first request with a poison line (the client
    raises bad_frame but keeps the connection open by design), then
    answers the second request properly: the resumption contract the
    crash-guard tests never pinned."""

    def __init__(self):
        self.sock = socket.socket()
        self.sock.bind(("127.0.0.1", 0))
        self.sock.listen(1)
        self.port = self.sock.getsockname()[1]
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        conn, _ = self.sock.accept()
        rfile = conn.makefile("r", encoding="utf-8")
        first = json.loads(rfile.readline())
        conn.sendall(b"{not json\n")
        second = json.loads(rfile.readline())
        resp = {"v": 1, "type": "response", "id": second["id"],
                "ts": "2027-01-01T00:00:01.000Z",
                "data": {"ok": True, "result": {"accepted": True}}}
        conn.sendall((json.dumps(resp) + "\n").encode())
        conn.close()
        self.sock.close()
