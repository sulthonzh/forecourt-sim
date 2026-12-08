import json
import os
import socket
import threading
import unittest

from forecourt_sim import ControllerClient, Envelope, ForecourtError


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


class TestControllerClient(unittest.TestCase):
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


@unittest.skipUnless(os.environ.get("FORECOURT_SIM_STATION"), "needs a live station")
class TestLiveStation(unittest.TestCase):
    def test_live_exchange(self):
        host, _, port = os.environ["FORECOURT_SIM_STATION"].partition(":")
        with ControllerClient(host, int(port)) as client:
            station = client.get_station()
            self.assertEqual(station["currency"], "IDR")
            event = client.next_event()
            self.assertTrue(event.type.startswith("event."))
