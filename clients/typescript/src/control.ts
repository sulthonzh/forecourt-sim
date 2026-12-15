// SPDX-License-Identifier: Apache-2.0
// HTTP client for the control plane (QA only: no authentication,
// never expose it beyond the host).

import type { Preset, ResponseData } from "./contract.js";
import { TimeoutError } from "./controller.js";

/** control.json clockState, with the frozen mode enum. */
export interface ClockState {
  now: string;
  nanos: number;
  mode: "real" | "manual";
  speed: number;
  seed: number;
}

/**
 * The control plane's error: every non-ok HTTP answer and every
 * network failure of this client. status 0 with code "network" means
 * the plane was unreachable; retryAfterMs is set (milliseconds) when
 * the answer carried Retry-After.
 */
export class ControlError extends Error {
  readonly status: number;
  readonly code: string;
  readonly body: unknown;
  readonly retryAfterMs?: number;
  constructor(status: number, code: string, message: string,
              opts: { body?: unknown; retryAfterMs?: number } = {}) {
    super(`${code}: ${message}`);
    this.name = "ControlError";
    this.status = status;
    this.code = code;
    this.body = opts.body;
    this.retryAfterMs = opts.retryAfterMs;
  }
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

/** HTTP client for the control plane (QA only). */
export class ControlClient {
  private readonly base: string;
  private readonly timeoutMs: number;

  constructor(base: string, opts: ControlClientOptions = {}) {
    this.base = base.replace(/\/$/, "");
    this.timeoutMs = opts.timeoutMs ?? 5000;
  }

  /** The control-plane full-contract escape hatch: any method and path the plane serves (R17). */
  async call<T = Record<string, unknown>>(method: string, path: string, body?: unknown): Promise<T> {
    let resp: Response;
    let text: string;
    try {
      resp = await fetch(this.base + path, {
        method,
        headers: { "Content-Type": "application/json" },
        // JSON.stringify throws on BigInt: the throw surfaces inside
        // the try below, where every TypeError - undici's
        // unreachable-plane reports and this encode failure alike -
        // is classified ControlError code "network" (this path is
        // QA-only, so no separate "encode" code exists)
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: AbortSignal.timeout(this.timeoutMs),
      });
      text = await resp.text();
    } catch (err) {
      // AbortSignal.timeout rejects with a TimeoutError DOMException
      // (AbortError on older runtimes): translate both into the one
      // exported TimeoutError that names the deadline
      if (err instanceof Error && (err.name === "TimeoutError" || err.name === "AbortError")) {
        throw new TimeoutError(this.timeoutMs, `control request ${method} ${path} timed out after ${this.timeoutMs} ms`, { cause: err });
      }
      // undici reports network failures (refused, reset, DNS) as
      // TypeError: classify them so one catch block can tell "plane
      // unreachable" from "plane answered badly"
      if (err instanceof TypeError) {
        throw new ControlError(0, "network", `control request ${method} ${path} failed: ${err.message}`);
      }
      throw err;
    }
    // text-first defensive parse: a non-JSON error body (an HTML 502
    // page from a proxy, an empty 500 body) must never escape as a
    // raw SyntaxError with the status lost
    let parsed: unknown;
    try {
      parsed = text ? JSON.parse(text) : undefined;
    } catch {
      parsed = undefined;
    }
    // a 2xx answer with a non-empty body that is not JSON is a
    // broken plane, not empty data: the typed SDK must reject, never
    // resolve undefined (the real plane always answers JSON; a proxy
    // or hostile endpoint may not). An empty 2xx body still resolves
    // undefined.
    if (resp.ok && text !== "" && parsed === undefined) {
      throw new ControlError(resp.status, "invalid_response", text.slice(0, 120));
    }
    if (!resp.ok) {
      const rd = parsed as ResponseData | undefined;
      const code = typeof rd?.error?.code === "string" ? rd.error.code : `http_${resp.status}`;
      const message = typeof rd?.error?.message === "string" ? rd.error.message : text.slice(0, 120);
      const retryRaw = resp.headers.get("retry-after");
      // trim and reject empty before Number(): Number("") is 0,
      // which would fake a zero-millisecond retry hint out of a
      // blank header
      const retryTrimmed = retryRaw === null ? "" : retryRaw.trim();
      const retrySeconds = retryTrimmed === "" ? Number.NaN : Number(retryTrimmed);
      throw new ControlError(resp.status, code, message, {
        body: parsed ?? text.slice(0, 120),
        retryAfterMs: Number.isFinite(retrySeconds) ? retrySeconds * 1000 : undefined,
      });
    }
    return parsed as T;
  }

  /** Liveness probe: answers { ok: true }. */
  health(): Promise<{ ok: boolean }> {
    return this.call("GET", "/healthz");
  }

  /** Read the sim clock (frozen mode enum: real or manual). */
  clock(): Promise<ClockState> {
    return this.call("GET", "/clock");
  }

  /** Advance the manual clock by ms; resolves with the new clock state. */
  advance(ms: number): Promise<ClockState> {
    return this.call("POST", "/clock", { advance_ms: ms });
  }

  /** Device map. The wire defines no schema for this response. */
  devices(): Promise<Record<string, unknown>> {
    return this.call("GET", "/devices");
  }

  /** Oracle report: expected versus gauge stock per tank. */
  oracle(): Promise<OracleReport> {
    return this.call("GET", "/oracle");
  }

  /** Feed one action body (17-value type enum) into the simulator. */
  action(body: ActionBody): Promise<{ accepted: boolean }> {
    return this.call("POST", "/actions", body);
  }

  /** Toggle one injected fault (fcc_mute, printer_offline, gauge_stale). */
  setFault(type: "fcc_mute" | "printer_offline" | "gauge_stale", on: boolean): Promise<{ faults: Record<string, boolean> }> {
    return this.call("POST", "/faults", { type, on });
  }

  /** Snapshot the sim state; an empty name is auto-assigned server-side. */
  snapshot(name = ""): Promise<{ id: string; ts: string; clock_nanos: number }> {
    return this.call("POST", "/snapshots", { name });
  }

  /** Reset to a snapshot, or to the initial state when empty. */
  reset(snapshotId = ""): Promise<Record<string, unknown>> {
    return this.call("POST", "/reset", { snapshot_id: snapshotId });
  }
}
