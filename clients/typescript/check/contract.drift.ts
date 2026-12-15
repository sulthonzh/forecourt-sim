// SPDX-License-Identifier: Apache-2.0
// Compile-time drift guard (issue #139): the contracts/v1 examples,
// read back through the client's own types. A schema field rename, a
// required-field change or a type change the TS mirror did not take
// fails this compile, which fails CI. JSON imports widen strings to
// `string` and merge heterogeneous array elements into one type with
// every property optional, so the "key" in checks below are runtime
// dispatch only, every read carries a non-null assertion, and
// enum-typed fields are asserted with an explicit literal cast.

import controllerMessagesJson from "../../../contracts/v1/examples/controller-messages.json" with { type: "json" };
import controlBodiesJson from "../../../contracts/v1/examples/control-bodies.json" with { type: "json" };
import type {
  AcceptedResult,
  AlarmData,
  Envelope,
  ErrorData,
  FpStatus,
  PriceChangedData,
  StationDocument,
  TotalsResult,
  Transaction,
} from "../src/contract.js";
import type { ActionBody, ClockState, OracleReport } from "../src/control.js";

// every controller example must be an Envelope (top-level shape).
// documented limit: the type and currency assertions below carry
// literal narrowing casts (JSON imports widen both to plain string).
const envelopes: Envelope[] = controllerMessagesJson.map((m) => ({ ...m, type: m.type as Envelope["type"] }));

const fpStates: FpStatus[] = [];
const transactions: Transaction[] = [];
const priceChanges: PriceChangedData[] = [];
const alarms: AlarmData[] = [];
const acceptedResults: AcceptedResult[] = [];
const totalsResults: TotalsResult[] = [];
const errorDatas: ErrorData[] = [];
const stationDocuments: StationDocument[] = [];
const getFpResults: FpStatus[] = [];

for (const m of controllerMessagesJson) {
  const d = m.data;

  // event.fp_state: the payload sits directly on data
  if ("transaction_pending" in d && "fuelling_point" in d) {
    fpStates.push({
      fuelling_point: d.fuelling_point!,
      state: d.state! as FpStatus["state"],
      authorised: d.authorised!,
      suspended: d.suspended!,
      transaction_pending: d.transaction_pending!,
      delivered_ml: d.delivered_ml!,
      amount_minor: d.amount_minor!,
      nozzle: d.nozzle,
      product_id: d.product_id,
      unit_price_minor: d.unit_price_minor,
      user_id: d.user_id,
    });
  }

  // event.transaction
  if ("ts_start" in d) {
    transactions.push({
      transaction_id: d.transaction_id!,
      fuelling_point: d.fuelling_point!,
      nozzle: d.nozzle!,
      user_id: d.user_id!,
      volume_ml: d.volume_ml!,
      amount_minor: d.amount_minor!,
      unit_price_minor: d.unit_price_minor!,
      volume_total_ml: d.volume_total_ml!,
      amount_total_minor: d.amount_total_minor!,
      ts: d.ts!,
      ts_start: d.ts_start!,
      tc_volume_ml: d.tc_volume_ml!,
      tag_length: d.tag_length!,
      tag: d.tag!,
    });
  }

  // event.price_changed (the set_price request body shares the shape)
  if ("product_id" in d && !("fuelling_point" in d) && !("nozzle" in d)) {
    priceChanges.push({ product_id: d.product_id!, unit_price_minor: d.unit_price_minor! });
  }

  // event.alarm
  if ("severity" in d) {
    alarms.push({
      code: d.code!,
      device: d.device,
      severity: d.severity! as AlarmData["severity"],
      detail: d.detail,
    });
  }

  // responses
  if ("ok" in d) {
    const r = d.result;
    if (d.ok === true && r !== undefined) {
      if ("station_id" in r) {
        stationDocuments.push({
          station_id: r.station_id!,
          name: r.name!,
          currency: r.currency! as StationDocument["currency"],
          products: r.products!.map((p) => ({ id: p.id!, name: p.name!, unit_price_minor: p.unit_price_minor! })),
          tanks: r.tanks!.map((t) => ({
            id: t.id!,
            product_id: t.product_id!,
            capacity_ml: t.capacity_ml!,
            opening_stock_ml: t.opening_stock_ml!,
          })),
          fuelling_points: r.fuelling_points!.map((fp) => ({
            id: fp.id!,
            label: fp.label!,
            nozzles: fp.nozzles!.map((n) => ({ id: n.id!, product_id: n.product_id! })),
          })),
        });
      } else if ("accepted" in r) {
        if ("unit_price_minor" in r) {
          acceptedResults.push({ accepted: r.accepted!, unit_price_minor: r.unit_price_minor! });
        } else {
          acceptedResults.push({ accepted: r.accepted! });
        }
      } else if ("volume_total_ml" in r) {
        totalsResults.push({
          nozzle: r.nozzle!,
          volume_total_ml: r.volume_total_ml!,
          amount_total_minor: r.amount_total_minor!,
        });
      } else if ("transaction_pending" in r) {
        getFpResults.push({
          fuelling_point: r.fuelling_point!,
          state: r.state! as FpStatus["state"],
          authorised: r.authorised!,
          suspended: r.suspended!,
          transaction_pending: r.transaction_pending!,
          delivered_ml: r.delivered_ml!,
          amount_minor: r.amount_minor!,
          nozzle: r.nozzle,
          product_id: r.product_id,
          unit_price_minor: r.unit_price_minor,
          user_id: r.user_id,
          transaction_id: r.transaction_id,
        });
      }
    } else if (d.ok === false && d.error !== undefined) {
      errorDatas.push({ code: d.error.code!, message: d.error.message! });
    }
  }
}

const clockStates: ClockState[] = [];
const actions: ActionBody[] = [];
const oracleReports: OracleReport[] = [];

for (const b of controlBodiesJson) {
  // clockState (control.json clockState)
  if ("nanos" in b) {
    clockStates.push({
      now: b.now!,
      nanos: b.nanos!,
      mode: b.mode! as ClockState["mode"],
      speed: b.speed!,
      seed: b.seed!,
    });
  }
  // action bodies (control.json action; the fault body {type, on} has
  // no client type and stays unchecked, like advance_ms and
  // snapshot_id)
  if ("type" in b && "fuelling_point" in b) {
    actions.push({
      type: b.type! as ActionBody["type"],
      fuelling_point: b.fuelling_point!,
    });
  }
  // oracleReport with the full oracleTank tree
  if ("tanks" in b) {
    oracleReports.push({
      tanks: b.tanks!.map((t) => ({
        tank_id: t.tank_id!,
        opening_ml: t.opening_ml!,
        delivered_ml: t.delivered_ml!,
        sold_ml: t.sold_ml!,
        expected_ml: t.expected_ml!,
        gauge_ml: t.gauge_ml!,
        variance_ml: t.variance_ml!,
        gauge_ts: t.gauge_ts!,
        stale: t.stale!,
      })),
    });
  }
}
