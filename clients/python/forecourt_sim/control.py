# SPDX-License-Identifier: Apache-2.0
import json
import socket
import urllib.error
import urllib.request

from .types import ForecourtError

_SNIPPET = 200


class ControlClient:
    """HTTP client for the control plane (QA only: no authentication,
    never expose it beyond the host)."""

    def __init__(self, base: str, timeout: float = 5.0):
        self._base = base.rstrip("/")
        self._timeout = timeout

    def call(self, method: str, path: str, body: dict | None = None) -> dict:
        data = None if body is None else json.dumps(body).encode("utf-8")
        req = urllib.request.Request(self._base + path, data=data, method=method,
                                     headers={"Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=self._timeout) as resp:
                return json.loads(resp.read().decode("utf-8"))
        except urllib.error.HTTPError as err:
            # read the whole body first: slicing before json.loads
            # would truncate a long contract body into the fallback
            try:
                raw = err.read(65536).decode("utf-8", errors="replace")
            except OSError as read_err:
                # the connection can drop mid-error-body: the read
                # itself failing is a network failure, not a contract
                # one, and must not escape this handler raw
                raise ForecourtError(
                    "network",
                    f"reading the error body failed: {read_err}") from None
            try:
                obj = json.loads(raw)
                code = obj["error"]["code"]
                message = obj["error"]["message"]
            except (json.JSONDecodeError, KeyError, TypeError):
                raise ForecourtError(f"http_{err.code}",
                                     raw[:_SNIPPET] or "no body") from None
            raise ForecourtError(code, message) from None
        except socket.timeout:
            raise ForecourtError(
                "timeout",
                f"control request {method} {path} timed out after "
                f"{self._timeout}s") from None
        except urllib.error.URLError as err:
            # a read timeout some stdlib versions wrap into URLError is
            # still the deadline firing, not a connection failure
            if isinstance(err.reason, socket.timeout):
                raise ForecourtError(
                    "timeout",
                    f"control request {method} {path} timed out after "
                    f"{self._timeout}s") from None
            raise ForecourtError("network", str(err.reason)) from None
        except OSError as err:
            # a connection the station closed without an answer (its
            # read deadline or its shed) is a network failure too
            raise ForecourtError("network", str(err)) from None

    def health(self) -> dict: return self.call("GET", "/healthz")
    def clock(self) -> dict: return self.call("GET", "/clock")
    def advance(self, ms: int) -> dict: return self.call("POST", "/clock", {"advance_ms": ms})
    def devices(self) -> dict: return self.call("GET", "/devices")
    def oracle(self) -> dict: return self.call("GET", "/oracle")
    def action(self, **body: object) -> dict: return self.call("POST", "/actions", body)
    def set_fault(self, type_: str, on: bool) -> dict:
        return self.call("POST", "/faults", {"type": type_, "on": on})
    def snapshot(self, name: str = "") -> dict:
        return self.call("POST", "/snapshots", {"name": name})
    def reset(self, snapshot_id: str = "") -> dict:
        return self.call("POST", "/reset", {"snapshot_id": snapshot_id})
