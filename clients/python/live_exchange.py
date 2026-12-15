# SPDX-License-Identifier: Apache-2.0
"""Live exchange smoke: one controller connection against a real
station. Authorises a fuelling point, reads the totals and waits for
at least one broadcast event. The station broadcasts every event to
every connection, so the client must tolerate events interleaved with
the pending request's response.

Usage: python live_exchange.py [host] [port]
"""

import os
import socket
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from forecourt_sim import ControllerClient, ForecourtError  # noqa: E402


def main() -> int:
    host = sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1"
    port = int(sys.argv[2]) if len(sys.argv) > 2 else 17001
    client = None
    for _ in range(50):
        try:
            client = ControllerClient(host, port, timeout=10.0)
            break
        except OSError:
            time.sleep(0.2)
    if client is None:
        print("FAIL: the station did not come up")
        return 1
    with client:
        station = client.get_station()
        if station.get("currency") != "IDR":
            print("FAIL: unexpected station doc")
            return 1
        client.authorise("FP1", user_id="ci-smoke",
                         preset={"kind": "none"}, nozzle="FP1.1")
        totals = client.get_totals("FP1.1")
        if totals.get("nozzle") != "FP1.1":
            print("FAIL: unexpected totals")
            return 1
        event = client.next_event()
        if not event.type.startswith("event."):
            print("FAIL: no broadcast event arrived")
            return 1
    print(f"live-exchange-ok authorise+get_totals+{event.type}")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except ForecourtError as err:
        print(f"FAIL: {err}")
        sys.exit(1)
    except BrokenPipeError:
        print("FAIL: the station closed the connection")
        sys.exit(1)
