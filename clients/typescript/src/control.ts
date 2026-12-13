// HTTP client for the control plane (QA only: no authentication,
// never expose it beyond the host).

import type { Preset } from "./contract.js";

export interface ClockState {
  now: string;
  nanos: number;
  mode: "real" | "manual";
  speed: number;
  seed: number;
}

export interface ControlError extends Error {
  status: number;
  body: { error?: { code: string; message: string } };
}

export interface ControlClientOptions {
  /**
   * Milliseconds before a request is abandoned when the control
   * plane never answers (default 5000). Applies to the whole
   * exchange: connect, headers and body.
   */
  timeoutMs?: number;
}

// control.json oracleTank
export interface OracleTank {
  tank_id: string;
  opening_ml: number;
  delivered_ml: number;
  sold_ml: number;
  expected_ml: number;
  gauge_ml: number;
  variance_ml: number;
  gauge_ts: string;
  stale: boolean;
}

// control.json oracleReport
export interface OracleReport {
  tanks: OracleTank[];
}

// control.json action: the 17-value type enum plus its optional fields
export type ActionType =
  | "authorise" | "preset" | "stop" | "lock" | "unlock" | "clear"
  | "set_price" | "nozzle_up" | "nozzle_down" | "keypad_preset"
  | "tag_read" | "card_inserted" | "payment_outcome" | "qr_scan"
  | "delivery" | "fill_zero" | "set_fill_mode";

export interface ActionBody {
  type: ActionType;
  fuelling_point?: string;
  nozzle?: string;
  user_id?: string;
  product_id?: string;
  tank?: string;
  reference?: string;
  tag?: string;
  outcome?: string;
  mode?: "realtime" | "instant";
  volume_ml?: number;
  amount_minor?: number;
  unit_price_minor?: number;
  preset?: Preset;
}

export class ControlClient {
  private readonly base: string;
  private readonly timeoutMs: number;

  constructor(base: string, opts: ControlClientOptions = {}) {
    this.base = base.replace(/\/$/, "");
    this.timeoutMs = opts.timeoutMs ?? 5000;
  }

  private async call<T>(method: string, path: string, body?: unknown): Promise<T> {
    let resp: Response;
    let parsed: T & { error?: { code: string; message: string } };
    try {
      resp = await fetch(this.base + path, {
        method,
        headers: { "Content-Type": "application/json" },
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: AbortSignal.timeout(this.timeoutMs),
      });
      parsed = (await resp.json()) as T & { error?: { code: string; message: string } };
    } catch (err) {
      // AbortSignal.timeout rejects with a TimeoutError DOMException
      // (AbortError on older runtimes): translate both into a plain
      // Error that names the deadline.
      if (err instanceof Error && (err.name === "TimeoutError" || err.name === "AbortError")) {
        throw new Error(`control request ${method} ${path} timed out after ${this.timeoutMs} ms`, { cause: err });
      }
      throw err;
    }
    if (!resp.ok) {
      const err = new Error(`${parsed?.error?.code ?? resp.statusText}: ${parsed?.error?.message ?? ""}`) as ControlError;
      err.status = resp.status;
      err.body = parsed;
      throw err;
    }
    return parsed;
  }

  health(): Promise<{ ok: boolean }> {
    return this.call("GET", "/healthz");
  }

  clock(): Promise<ClockState> {
    return this.call("GET", "/clock");
  }

  advance(ms: number): Promise<ClockState> {
    return this.call("POST", "/clock", { advance_ms: ms });
  }

  devices(): Promise<Record<string, unknown>> {
    return this.call("GET", "/devices");
  }

  oracle(): Promise<OracleReport> {
    return this.call("GET", "/oracle");
  }

  action(body: ActionBody): Promise<{ accepted: boolean }> {
    return this.call("POST", "/actions", body);
  }

  setFault(type: "fcc_mute" | "printer_offline" | "gauge_stale", on: boolean): Promise<{ faults: Record<string, boolean> }> {
    return this.call("POST", "/faults", { type, on });
  }

  snapshot(name = ""): Promise<{ id: string; ts: string; clock_nanos: number }> {
    return this.call("POST", "/snapshots", { name });
  }

  reset(snapshotId = ""): Promise<Record<string, unknown>> {
    return this.call("POST", "/reset", { snapshot_id: snapshotId });
  }
}
