# SPDX-License-Identifier: Apache-2.0
import json


class ForecourtError(Exception):
    def __init__(self, code: str, message: str):
        super().__init__(f"{code}: {message}")
        self.code = code
        self.message = message


class Envelope:
    def __init__(self, v: int, type_: str, id: str = "", ts: str = "",
                 data: dict | None = None, seq: int | None = None):
        self.v = v
        self.type = type_
        self.id = id
        self.ts = ts
        self.data = data
        self.seq = seq

    @staticmethod
    def decode(line: str) -> "Envelope":
        snippet = line.rstrip("\n")[:120]
        try:
            obj = json.loads(line)
            return Envelope(obj["v"], obj["type"], obj.get("id", ""),
                            obj.get("ts", ""), obj.get("data"),
                            seq=obj.get("seq"))
        except (json.JSONDecodeError, KeyError, TypeError):
            raise ForecourtError("bad_frame",
                                 snippet or "empty frame") from None

    def encode(self) -> str:
        obj: dict = {"v": self.v, "type": self.type}
        if self.id:
            obj["id"] = self.id
        if self.ts:
            obj["ts"] = self.ts
        if self.data is not None:
            obj["data"] = self.data
        if self.seq is not None:
            obj["seq"] = self.seq
        return json.dumps(obj, separators=(",", ":"))
