# SPDX-License-Identifier: Apache-2.0
import itertools
import socket
import time
from collections import deque
from datetime import datetime, timezone

from .types import Envelope, ForecourtError

V1 = 1
MAX_FRAME = 1 << 20  # the station's frame cap: frames up to 1 MiB


def now_ts() -> str:
    """The schema requires ts on every envelope; the client sends its
    own wall clock in UTC (the station answers in virtual time)."""
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


class ControllerClient:
    """NDJSON client for the forecourt controller contract v1."""

    def __init__(self, host: str, port: int, timeout: float = 5.0):
        self._sock = socket.create_connection((host, port), timeout=timeout)
        self._rfile = self._sock.makefile("r", encoding="utf-8")
        self._timeout = timeout
        self._closed = False
        self._ids = itertools.count(1)
        self._events: deque[Envelope] = deque()

    def close(self) -> None:
        self._closed = True
        self._rfile.close()
        self._sock.close()

    def __enter__(self) -> "ControllerClient":
        return self

    def __exit__(self, *exc: object) -> None:
        self.close()

    def _fail_closed(self) -> None:
        """Tear the connection down and fail-stop: framing after a
        timeout or an oversized frame is untrustworthy, so every
        later call refuses instead of resuming reads."""
        self._closed = True
        try:
            self._rfile.close()
        finally:
            self._sock.close()

    def _require_open(self) -> None:
        if self._closed:
            raise ForecourtError("closed", "the client is closed")

    def request(self, type_: str, data: dict | None = None) -> dict:
        self._require_open()
        req = Envelope(V1, f"request.{type_}", str(next(self._ids)),
                       ts=now_ts(), data=data or {})
        try:
            self._sock.sendall((req.encode() + "\n").encode("utf-8"))
        except socket.timeout:
            self._fail_closed()
            raise ForecourtError(
                "timeout",
                f"no response for {type_} within {self._timeout}s") from None
        except OSError:
            # a reset that landed while the client idled between calls
            # is a dead wire: mark closed so later calls refuse instead
            # of crashing on the next write
            self._closed = True
            raise ForecourtError("closed",
                                 "controller closed the connection") from None
        # one absolute wall-clock deadline per request: a station that
        # keeps broadcasting events cannot extend it, and no framing
        # survives a timeout, so the connection is closed for good
        deadline = time.monotonic() + self._timeout
        # envelopes that arrive before the response are the station's
        # broadcasts (every event reaches every connection); queue them
        # and keep waiting for the id that matches the pending request
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                self._fail_closed()
                raise ForecourtError(
                    "timeout",
                    f"no response for {type_} within {self._timeout}s") from None
            # the idle clock resets per read: re-arm the socket timeout
            # to the remaining budget every iteration so no single read
            # can stretch past the absolute deadline
            self._sock.settimeout(remaining)
            try:
                line = self._rfile.readline(MAX_FRAME + 1)
            except socket.timeout:
                self._fail_closed()
                raise ForecourtError(
                    "timeout",
                    f"no response for {type_} within {self._timeout}s") from None
            except UnicodeDecodeError:
                raise ForecourtError(
                    "bad_frame", "the frame is not valid UTF-8") from None
            except ConnectionResetError:
                # a reset is a dead wire: mark closed so later calls
                # refuse instead of crashing on the next read
                self._closed = True
                raise ForecourtError("closed",
                                     "controller closed the connection") from None
            finally:
                if not self._closed:
                    self._sock.settimeout(self._timeout)
            if not line:
                self._closed = True
                raise ForecourtError("closed",
                                     "controller closed the connection")
            if len(line) > MAX_FRAME:
                self._fail_closed()
                raise ForecourtError(
                    "frame_too_large",
                    f"a frame exceeded the {MAX_FRAME} byte cap") from None
            resp = Envelope.decode(line)
            if resp.id == req.id:
                break
            if resp.type != "response":
                self._events.append(resp)
            # a late response for an already-settled request is
            # dropped, never queued: the TS twin drops it (R18 was
            # TS-scoped; a hostile station must not leak response
            # envelopes into the event stream)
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
        self._require_open()
        if self._events:
            return self._events.popleft()
        try:
            line = self._rfile.readline(MAX_FRAME + 1)
        except socket.timeout:
            raise ForecourtError(
                "timeout", "no event within the socket timeout") from None
        except UnicodeDecodeError:
            raise ForecourtError(
                "bad_frame", "the frame is not valid UTF-8") from None
        except ConnectionResetError:
            self._closed = True
            raise ForecourtError("closed",
                                 "controller closed the connection") from None
        if not line:
            self._closed = True
            raise ForecourtError("closed", "controller closed the connection")
        if len(line) > MAX_FRAME:
            self._fail_closed()
            raise ForecourtError(
                "frame_too_large",
                f"a frame exceeded the {MAX_FRAME} byte cap") from None
        return Envelope.decode(line)

    def get_station(self) -> dict:
        return self.request("get_station")

    def authorise(self, fuelling_point: str, *, user_id: str | None = None,
                  preset: dict | None = None,
                  nozzle: str | None = None) -> dict:
        data: dict = {"fuelling_point": fuelling_point}
        if preset is None:
            # the default applies only when the argument is omitted:
            # an explicitly passed {} must reach the wire untouched
            preset = {"kind": "none"}
        data["preset"] = preset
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

    def get_totals(self, nozzle: str) -> dict:
        return self.request("get_totals", {"nozzle": nozzle})
