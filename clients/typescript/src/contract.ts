// Mirrors the contracts/v1 schemas one to one.

export interface Envelope<D = Record<string, unknown>> {
  v: number;
  type: string;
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
  currency: string;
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
