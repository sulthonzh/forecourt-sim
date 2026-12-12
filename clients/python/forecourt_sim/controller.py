import itertools
import socket
from collections import deque
from datetime import datetime, timezone

from .types import Envelope, ForecourtError

V1 = 1


def now_ts() -> str:
    """The schema requires ts on every envelope; the client sends its
    own wall clock in UTC (the station answers in virtual time)."""
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


class ControllerClient:
    """NDJSON client for the forecourt controller contract v1."""

    def __init__(self, host: str, port: int, timeout: float = 5.0):
        self._sock = socket.create_connection((host, port), timeout=timeout)
        self._rfile = self._sock.makefile("r", encoding="utf-8")
        self._ids = itertools.count(1)
        self._events: deque[Envelope] = deque()

    def close(self) -> None:
        self._rfile.close()
        self._sock.close()

    def __enter__(self) -> "ControllerClient":
        return self

    def __exit__(self, *exc: object) -> None:
        self.close()

    def request(self, type_: str, data: dict | None = None) -> dict:
        req = Envelope(V1, f"request.{type_}", str(next(self._ids)),
                       ts=now_ts(), data=data or {})
        self._sock.sendall((req.encode() + "\n").encode("utf-8"))
        # envelopes that arrive before the response are the station's
        # broadcasts (every event reaches every connection); queue them
        # and keep waiting for the id that matches the pending request
        while True:
            try:
                line = self._rfile.readline()
            except socket.timeout:
                raise ForecourtError(
                    "timeout", "no answer within the socket timeout") from None
            if not line:
                raise ForecourtError("closed", "controller closed the connection")
            resp = Envelope.decode(line)
            if resp.id == req.id:
                break
            self._events.append(resp)
        rd = resp.data or {}
        if not rd.get("ok", False):
            err = rd.get("error", {})
            raise ForecourtError(err.get("code", "error"), err.get("message", ""))
        return rd.get("result", {})

    def take_events(self) -> list[Envelope]:
        """Every event queued while waiting for request responses,
        oldest first."""
        out = list(self._events)
        self._events.clear()
        return out

    def next_event(self) -> Envelope:
        """Block for the next unsolicited event envelope; events queued
        while a request was pending answer first."""
        if self._events:
            return self._events.popleft()
        try:
            line = self._rfile.readline()
        except socket.timeout:
            raise ForecourtError(
                "timeout", "no answer within the socket timeout") from None
        if not line:
            raise ForecourtError("closed", "controller closed the connection")
        return Envelope.decode(line)

    def get_station(self) -> dict:
        return self.request("get_station")

    def authorise(self, fuelling_point: str, user_id: str | None = None,
                  preset: dict | None = None, nozzle: str = "") -> dict:
        data: dict = {"fuelling_point": fuelling_point,
                      "preset": preset or {"kind": "none"}}
        if user_id:
            # the id schema requires minLength 1; an absent user id is
            # omitted, never sent as an empty string
            data["user_id"] = user_id
        if nozzle:
            data["nozzle"] = nozzle
        return self.request("authorise", data)

    def stop(self, fuelling_point: str) -> dict:
        return self.request("stop", {"fuelling_point": fuelling_point})

    def clear(self, fuelling_point: str) -> dict:
        return self.request("clear", {"fuelling_point": fuelling_point})

    def set_price(self, product_id: str, unit_price_minor: int) -> dict:
        return self.request("set_price",
                            {"product_id": product_id, "unit_price_minor": unit_price_minor})

    def totals(self, nozzle: str) -> dict:
        return self.request("get_totals", {"nozzle": nozzle})
