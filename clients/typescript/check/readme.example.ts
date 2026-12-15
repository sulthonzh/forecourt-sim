// SPDX-License-Identifier: Apache-2.0
// The README's usage example (README.md:23-31), compiled verbatim
// against the SDK's real types. If this file stops compiling, the
// README teaches a flow the SDK rejects.
import { ControllerClient } from "../src/controller.js";

const pos = new ControllerClient("127.0.0.1", 17001);
await pos.connect();

pos.onEvent((env) => {
  if (env.type === "event.transaction") {
    console.log(env.data.volume_ml, "mL for", env.data.amount_minor, "IDR");
  }
});

await pos.authorise("FP1", { userId: "cashier-1", preset: { kind: "volume", volume_ml: 10000 } });
