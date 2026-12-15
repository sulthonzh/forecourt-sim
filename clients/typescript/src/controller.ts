// SPDX-License-Identifier: Apache-2.0
import { Socket } from "node:net";
import type {
  AcceptedResult,
  ControllerEvent,
  Envelope,
  Preset,
  ResponseData,
  StationDocument,
  TotalsResult,
} from "./contract.js";

export class ForecourtError extends Error {
  readonly code: string;
  constructor(code: string, message: string) {
    super(`${code}: ${message}`);
    this.code = code;
  }
}

// ONE timeout identity for both transports: the controller request
// deadline and the control-plane deadline both throw this.
export class TimeoutError extends Error {
  readonly code: string;
  readonly deadlineMs: number;
  constructor(deadlineMs: number, message: string, opts: { cause?: unknown } = {}) {
    super(`timeout: ${message}`, { cause: opts.cause });
    this.name = "TimeoutError";
    this.code = "timeout";
    this.deadlineMs = deadlineMs;
  }
}

// The schema requires ts on every envelope; the client sends its own
// wall clock in UTC (the station answers in virtual time).
function nowTs(): string {
  return new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
}

// The station's frame cap: frames up to 1 MiB. The arithmetic is the
// server's own (internal/server maxFrame, pinned by
// TestFrameBoundaryExact) and the py twin's (MAX_FRAME): the frame
// total counts its newline, and length past the cap with no newline
// is an oversized frame that fail-stops the connection.
const MAX_FRAME = 1 << 20;

/**
 * Options for authorise(): every field is optional and omitted from
 * the wire when absent or empty.
 */
export interface AuthoriseOptions {
  /** Cashier or payer id (schema id: minLength 1). */
  userId?: string;
  /** Volume, amount, full tank or none; defaults to { kind: "none" }. */
  preset?: Preset;
  /** Specific nozzle id (schema id: minLength 1). */
  nozzle?: string;
}

/**
 * Typed NDJSON-over-TCP client for the forecourt-sim controller
 * contract. One connection, single-threaded: create one instance per
 * POS process, connect() once, and build a new instance after the
 * wire closes (no reconnect by design).
 */
export class ControllerClient {
  private readonly socket: Socket;
  private buffer = "";
  private nextId = 1;
  private connected = false;
  private readonly pending = new Map<string, (r: Envelope) => void>();
  private readonly listeners: ((env: ControllerEvent) => void)[] = [];
  private readonly errorHandlers: ((err: unknown) => void)[] = [];

  /**
   * @param timeoutMs per-request deadline in milliseconds (default
   * 5000). The same deadline bounds connect().
   */
  constructor(private readonly host: string, private readonly port: number,
              private readonly timeoutMs = 5000) {
    this.socket = new Socket();
    this.socket.setEncoding("utf8");
    this.socket.on("data", (chunk: string) => this.onData(chunk));
    // a socket error or a close settles every pending request as
    // "closed" and notifies onError: a dead wire is never misread as
    // a slow station
    this.socket.on("error", (err: Error) => this.onSocketDown(`socket error: ${err.message}`));
    this.socket.on("close", () => this.onSocketDown("the station closed the connection"));
  }

  /**
   * Open the TCP connection. The same deadline as the requests
   * applies: rejects with TimeoutError when the handshake does not
   * complete in time and with ForecourtError code "closed" when the
   * socket errors or closes first. Resolves at once when already
   * connected.
   */
  connect(): Promise<void> {
    if (this.connected) return Promise.resolve();
    if (this.socket.destroyed) {
      return Promise.reject(new ForecourtError("closed", "the socket is destroyed; create a new ControllerClient"));
    }
    return new Promise((resolve, reject) => {
      let settled = false;
      const onConnect = () => {
        if (settled) return;
        settled = true;
        cleanup();
        this.connected = true;
        resolve();
      };
      const onClose = () => {
        if (settled) return;
        settled = true;
        cleanup();
        reject(new ForecourtError("closed", "the socket closed before connect completed"));
      };
      const onError = (err: Error) => {
        if (settled) return;
        settled = true;
        cleanup();
        reject(new ForecourtError("closed", `socket error: ${err.message}`));
      };
      const timer = setTimeout(() => {
        if (settled) return;
        settled = true;
        cleanup();
        this.socket.destroy();
        reject(new TimeoutError(this.timeoutMs, `connect did not complete within ${this.timeoutMs} ms`));
      }, this.timeoutMs);
      const cleanup = () => {
        clearTimeout(timer);
        this.socket.off("connect", onConnect);
        this.socket.off("close", onClose);
        this.socket.off("error", onError);
      };
      this.socket.once("connect", onConnect);
      this.socket.once("close", onClose);
      this.socket.once("error", onError);
      this.socket.connect(this.port, this.host);
    });
  }

  /** Destroy the socket. Pending requests reject with code "closed". */
  close(): void {
    this.connected = false;
    this.socket.destroy();
  }

  /**
   * Register a sink for out-of-band failures: malformed frames,
   * throwing event listeners, socket errors and closes. The client
   * never crashes the host on data. Multiple handlers are allowed;
   * a handler that throws is itself ignored.
   */
  onError(handler: (err: unknown) => void): void {
    this.errorHandlers.push(handler);
  }

  /**
   * Subscribe to controller events: the four frozen event types,
   * with env.data narrowed by env.type. Returns an unsubscribe
   * function. Throws ForecourtError code "closed" when the client is
   * not connected.
   */
  onEvent(handler: (env: ControllerEvent) => void): () => void {
    if (!this.connected) {
      throw new ForecourtError("closed", "the client is not connected");
    }
    this.listeners.push(handler);
    return () => {
      const i = this.listeners.indexOf(handler);
      if (i !== -1) this.listeners.splice(i, 1);
    };
  }

  private raiseError(err: unknown): void {
    for (const h of this.errorHandlers) {
      try {
        h(err);
      } catch {
        // an error handler that throws must not take the client down
      }
    }
  }

  private onSocketDown(reason: string): void {
    this.connected = false;
    const err = new ForecourtError("closed", reason);
    // settle the pending requests first so awaiting consumers fail
    // fast instead of waiting out their deadlines
    for (const [id, settle] of this.pending) {
      this.pending.delete(id);
      settle({
        v: 1, type: "response", ts: nowTs(),
        // the bare reason, not err.message: the pending translation
        // prefixes the code exactly once (failStop passes bare the
        // same way); err.message would double it
        data: { ok: false, error: { code: err.code, message: reason } },
      });
    }
    this.raiseError(err);
  }

  // The frame cap's fail-stop: the py twin's _fail_closed. Settles
  // every pending request with the typed error, notifies onError,
  // resets the buffer and tears the connection down; later calls
  // refuse as "closed" (the connected guard). Takes the bare code and
  // message (not a built ForecourtError): the synthetic wire error
  // carries the bare text the station would have sent, and the
  // pending translation adds the code prefix exactly once. Kept
  // separate from onSocketDown on purpose: the cap fires while the
  // transport is still alive and must destroy it, while the
  // socket-down paths run after the transport is already gone. No
  // other path routes here; the destroy fires the socket's close
  // event, which reports the teardown as a second "closed" onError
  // emission.
  private failStop(code: string, message: string): void {
    this.connected = false;
    this.buffer = "";
    this.socket.destroy();
    // settle the pending requests first so awaiting consumers fail
    // fast instead of waiting out their deadlines
    for (const [id, settle] of this.pending) {
      this.pending.delete(id);
      settle({
        v: 1, type: "response", ts: nowTs(),
        data: { ok: false, error: { code, message } },
      });
    }
    this.raiseError(new ForecourtError(code, message));
  }

  private onData(chunk: string): void {
    this.buffer += chunk;
    let nl: number;
    while ((nl = this.buffer.indexOf("\n")) !== -1) {
      const line = this.buffer.slice(0, nl);
      // the cap, arm 2: the frame total (the line plus its newline)
      // is past the cap. Checked before the parse so an oversized
      // frame reports frame_too_large, never malformed_frame.
      if (line.length + 1 > MAX_FRAME) {
        this.failStop("frame_too_large", `a frame exceeded the ${MAX_FRAME} byte cap`);
        return;
      }
      // drain BEFORE parse: a poison line is discarded and the client
      // answers the next valid frame (the order is load-bearing)
      this.buffer = this.buffer.slice(nl + 1);
      let env: Envelope;
      try {
        env = JSON.parse(line) as Envelope;
      } catch {
        this.raiseError(new ForecourtError("malformed_frame", line.slice(0, 80)));
        continue;
      }
      // JSON.parse("null") - or a bare string or number - parses
      // without throwing: a non-object frame is a malformed frame
      // exactly like unparseable text, not a crash on env.type
      if (env === null || typeof env !== "object" || Array.isArray(env)) {
        this.raiseError(new ForecourtError("malformed_frame", line.slice(0, 80)));
        continue;
      }
      // only genuine responses settle pending requests: an event (no
      // id) or a late response for an already-settled request must
      // not steal a pending slot
      if (env.type === "response" && env.id !== undefined && this.pending.has(env.id)) {
        this.pending.get(env.id)!(env);
        this.pending.delete(env.id);
      } else if (env.type !== "response") {
        // one listener throwing must not kill the loop or the others;
        // late responses matching no pending id are dropped (never
        // leaked into the event stream)
        for (const l of this.listeners) {
          try {
            // the socket boundary cast: everything that reaches the
            // listeners is event-shaped (responses settled pending
            // above)
            l(env as ControllerEvent);
          } catch (err) {
            this.raiseError(err);
          }
        }
      }
    }
    // the cap, arm 1: the loop drained every complete line, so what
    // remains is newline-free; past the cap it is the py twin's
    // readline(MAX_FRAME + 1) returning more than MAX_FRAME bytes.
    // Framing after an oversized frame is untrustworthy, so the
    // connection fail-stops (the py twin's _fail_closed) instead of
    // buffering forever. Checked here, after the loop: one write
    // carrying a valid frame AND an oversized unterminated tail must
    // still answer the valid frame before the cap fires.
    if (this.buffer.length > MAX_FRAME) {
      this.failStop("frame_too_large", `a frame exceeded the ${MAX_FRAME} byte cap`);
      return;
    }
  }

  /**
   * The full-contract escape: send any request type the schema
   * names, including the ones without a named method. Rejects with
   * ForecourtError (the wire error code), TimeoutError on the
   * deadline, or ForecourtError code "encode" when the data carries
   * a value JSON cannot encode.
   */
  request<D = Record<string, unknown>>(method: string, data: Record<string, unknown> = {}): Promise<D> {
    if (!this.connected) {
      return Promise.reject(new ForecourtError("closed", "the client is not connected"));
    }
    const id = String(this.nextId++);
    return new Promise<D>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new TimeoutError(this.timeoutMs, `no response for ${method}`));
      }, this.timeoutMs);
      this.pending.set(id, (resp) => {
        clearTimeout(timer);
        const rd = resp.data as ResponseData | undefined;
        if (rd === undefined || !rd.ok) {
          reject(new ForecourtError(rd?.error?.code ?? "error", rd?.error?.message ?? ""));
          return;
        }
        resolve(rd.result as D);
      });
      const env: Envelope = { v: 1, type: `request.${method}`, id, ts: nowTs(), data };
      let payload: string;
      try {
        // JSON.stringify throws on BigInt: fail the request as a
        // typed ForecourtError instead of a raw TypeError
        payload = JSON.stringify(env) + "\n";
      } catch {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(new ForecourtError("encode", `request ${method} carries a value JSON cannot encode`));
        return;
      }
      this.socket.write(payload);
    });
  }

  /** Full station document: products, prices, tanks, fuelling points. */
  getStation(): Promise<StationDocument> {
    return this.request<StationDocument>("get_station");
  }

  /**
   * Authorise a fuelling point. userId and nozzle are omitted from
   * the wire when absent or empty (the id schemas require minLength
   * 1); preset defaults to { kind: "none" }.
   */
  authorise(fuellingPoint: string, opts: AuthoriseOptions = {}): Promise<AcceptedResult> {
    const data: Record<string, unknown> = {
      fuelling_point: fuellingPoint,
      preset: opts.preset ?? { kind: "none" },
    };
    if (opts.userId) data.user_id = opts.userId;
    if (opts.nozzle) data.nozzle = opts.nozzle;
    return this.request<AcceptedResult>("authorise", data);
  }

  /** Suspend dispensing on a fuelling point. */
  stop(fuellingPoint: string): Promise<AcceptedResult> {
    return this.request<AcceptedResult>("stop", { fuelling_point: fuellingPoint });
  }

  /** Acknowledge a delivered transaction on a fuelling point. */
  clear(fuellingPoint: string): Promise<AcceptedResult> {
    return this.request<AcceptedResult>("clear", { fuelling_point: fuellingPoint });
  }

  /** Set a product's unit price in IDR minor units. */
  setPrice(productId: string, unitPriceMinor: number): Promise<AcceptedResult> {
    return this.request<AcceptedResult>("set_price", { product_id: productId, unit_price_minor: unitPriceMinor });
  }

  /** Per-nozzle totalisers for one nozzle id. */
  getTotals(nozzle: string): Promise<TotalsResult> {
    return this.request<TotalsResult>("get_totals", { nozzle });
  }
}
