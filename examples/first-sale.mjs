// SPDX-License-Identifier: Apache-2.0
// The first-sale journey (RUNBOOK Task 4) as a runnable script:
// authorise, nozzle up, pump, transaction, oracle. Run it against a
// running station - locally "make compose-up" then this file, or the
// CI client job's station - after building the client:
//
//     cd clients/typescript && npm ci && npm run build
//     node examples/first-sale.mjs

import { ControllerClient, ControlClient } from "../clients/typescript/dist/index.js";

const control = new ControlClient("http://127.0.0.1:17100");
const pos = new ControllerClient("127.0.0.1", 17001);
await pos.connect();
const transaction = new Promise((resolve) => {
  pos.onEvent((env) => {
    if (env.type === "event.transaction") resolve(env);
  });
});
try {
  console.log("station:", (await pos.getStation()).name);
  console.log("authorise:", await pos.authorise("FP1", {
    userId: "cashier-1",
    preset: { kind: "volume", volume_ml: 10000 },
    nozzle: "FP1.1",
  }));
  console.log("nozzle_up:", await control.action({
    type: "nozzle_up", fuelling_point: "FP1",
  }));
  await control.advance(20000);
  const env = await transaction;
  console.log(`transaction: ${env.data.volume_ml} mL for ${env.data.amount_minor} IDR`);
  console.log("clear:", await pos.clear("FP1"));
} finally {
  pos.close();
}
const oracle = await control.oracle();
const tank = oracle.tanks[0];
console.log("oracle:", {
  tank_id: tank.tank_id, sold_ml: tank.sold_ml,
  expected_ml: tank.expected_ml, gauge_ml: tank.gauge_ml,
  variance_ml: tank.variance_ml,
});
if (tank.sold_ml !== 10000) throw new Error(`oracle sold drifted: ${tank.sold_ml}`);
if (Math.abs(tank.gauge_ml - tank.expected_ml) > 40) {
  throw new Error(`oracle variance drifted: gauge ${tank.gauge_ml} expected ${tank.expected_ml}`);
}
console.log("first-sale-ok");
