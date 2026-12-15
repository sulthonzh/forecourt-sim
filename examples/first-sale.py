# SPDX-License-Identifier: Apache-2.0
"""The first-sale journey (RUNBOOK Task 4) as a runnable script:
authorise, nozzle up, pump, transaction, oracle. Run it against a
running station - locally "make compose-up" then this file, or the
CI client job's station - with the python client on the path:

    PYTHONPATH=clients/python python3 examples/first-sale.py
"""

import os
import sys

sys.path.insert(0, os.path.join(
    os.path.dirname(os.path.abspath(__file__)), "..", "clients", "python"))

from forecourt_sim import ControlClient, ControllerClient  # noqa: E402


def main() -> int:
    control = ControlClient("http://127.0.0.1:17100")
    with ControllerClient("127.0.0.1", 17001) as pos:
        print("station:", pos.get_station()["name"])
        print("authorise:", pos.authorise("FP1", user_id="cashier-1",
              preset={"kind": "volume", "volume_ml": 10000}, nozzle="FP1.1"))
        print("nozzle_up:", control.action(type="nozzle_up", fuelling_point="FP1"))
        control.advance(20000)
        while True:
            ev = pos.next_event()
            if ev.type == "event.transaction":
                print(f"transaction: {ev.data['volume_ml']} mL "
                      f"for {ev.data['amount_minor']} IDR")
                break
        print("clear:", pos.clear("FP1"))
    oracle = control.oracle()
    tank = oracle["tanks"][0]
    print("oracle:", {k: tank[k] for k in
          ("tank_id", "sold_ml", "expected_ml", "gauge_ml", "variance_ml")})
    assert tank["sold_ml"] == 10000, f"oracle sold drifted: {tank['sold_ml']}"
    assert abs(tank["gauge_ml"] - tank["expected_ml"]) <= 40, (
        f"oracle variance drifted: gauge {tank['gauge_ml']} "
        f"expected {tank['expected_ml']}")
    print("first-sale-ok")
    return 0


if __name__ == "__main__":
    sys.exit(main())
