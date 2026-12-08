import json
import urllib.request


class ControlClient:
    """HTTP client for the control plane (QA only: no authentication,
    never expose it beyond the host)."""

    def __init__(self, base: str):
        self._base = base.rstrip("/")

    def _call(self, method: str, path: str, body: dict | None = None) -> dict:
        data = None if body is None else json.dumps(body).encode("utf-8")
        req = urllib.request.Request(self._base + path, data=data, method=method,
                                     headers={"Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=5) as resp:
            return json.loads(resp.read().decode("utf-8"))

    def health(self) -> dict: return self._call("GET", "/healthz")
    def clock(self) -> dict: return self._call("GET", "/clock")
    def advance(self, ms: int) -> dict: return self._call("POST", "/clock", {"advance_ms": ms})
    def devices(self) -> dict: return self._call("GET", "/devices")
    def oracle(self) -> dict: return self._call("GET", "/oracle")
    def action(self, **body: object) -> dict: return self._call("POST", "/actions", body)
    def set_fault(self, type_: str, on: bool) -> dict:
        return self._call("POST", "/faults", {"type": type_, "on": on})
    def snapshot(self, name: str = "") -> dict:
        return self._call("POST", "/snapshots", {"name": name})
    def reset(self, snapshot_id: str = "") -> dict:
        return self._call("POST", "/reset", {"snapshot_id": snapshot_id})
