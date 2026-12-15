// SPDX-License-Identifier: Apache-2.0
// Mirrors the contracts/v1 schemas one to one.

export interface Envelope<D = Record<string, unknown>> {
  v: number;
  type: "response" | `request.${string}` | `event.${string}`;
  id?: string;
  seq?: number;
  ts: string;
  data?: D;
}

export interface ErrorData {
  code: string;
  message: string;
}

export interface ResponseData<R = Record<string, unknown>> {
  ok: boolean;
  result?: R;
  error?: ErrorData;
}

export interface Product {
  id: string;
  name: string;
  unit_price_minor: number;
}

export interface Tank {
  id: string;
  product_id: string;
  capacity_ml: number;
  opening_stock_ml: number;
}

export interface Nozzle {
  id: string;
  product_id: string;
}

export interface FuellingPoint {
  id: string;
  label: string;
  nozzles: Nozzle[];
}

export interface StationDocument {
  station_id: string;
  name: string;
  currency: "IDR";
  products: Product[];
  tanks: Tank[];
  fuelling_points: FuellingPoint[];
}

export interface Preset {
  kind: "none" | "volume" | "amount" | "full_tank";
  volume_ml?: number;
  amount_minor?: number;
}

export interface FpStatus {
  fuelling_point: string;
  state: "IDLE" | "NOZZLE" | "FILLING" | "OFFLINE";
  authorised: boolean;
  suspended: boolean;
  transaction_pending: boolean;
  nozzle?: string;
  product_id?: string;
  delivered_ml: number;
  amount_minor: number;
  unit_price_minor?: number;
  user_id?: string;
  transaction_id?: number;
}

export interface Transaction {
  transaction_id: number;
  fuelling_point: string;
  nozzle: string;
  user_id: string;
  volume_ml: number;
  amount_minor: number;
  unit_price_minor: number;
  volume_total_ml: number;
  amount_total_minor: number;
  ts: string;
  ts_start: string;
  tc_volume_ml: number;
  tag_length: number;
  tag: string;
}

// controller.json:38-41 acceptedResult
export interface AcceptedResult {
  accepted: boolean;
  unit_price_minor?: number;
}

// controller.json:80-83 priceChangedData
export interface PriceChangedData {
  product_id: string;
  unit_price_minor: number;
}

// controller.json:88-91 alarmData
export interface AlarmData {
  code: string;
  device?: string;
  severity: "info" | "warning" | "critical";
  detail?: string;
}

// the get_totals wire result (the totalsQuery response)
export interface TotalsResult {
  nozzle: string;
  volume_total_ml: number;
  amount_total_minor: number;
}

// The controller channel's event union: exactly the four frozen
// eventTypes members of controller.json (device_status moved off the
// controller channel and has no TS mirror). The union narrows data
// by type. The Envelope intersection intentionally keeps a string
// index signature on data (thin-client ergonomics: unknown-key
// access stays possible at compile time; the drift check pins the
// known members).
export type ControllerEvent =
  | (Envelope & { type: "event.fp_state"; data: FpStatus })
  | (Envelope & { type: "event.transaction"; data: Transaction })
  | (Envelope & { type: "event.price_changed"; data: PriceChangedData })
  | (Envelope & { type: "event.alarm"; data: AlarmData });
