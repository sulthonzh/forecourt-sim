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

export class ControllerClient {
  private readonly socket: Socket;
  private buffer = "";
  private nextId = 1;
  private connected = false;
  private readonly pending = new Map<string, (r: Envelope) => void>();
  private readonly listeners: ((env: ControllerEvent) => void)[] = [];
  private readonly errorHandlers: ((err: unknown) => void)[] = [];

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

  close(): void {
    this.connected = false;
    this.socket.destroy();
  }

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

  // Register a sink for out-of-band failures: malformed frames and
  // throwing event listeners route here. The client never crashes
  // the host on data. Multiple handlers are allowed; a handler that
  // throws is itself ignored.
  onError(handler: (err: unknown) => void): void {
    this.errorHandlers.push(handler);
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
        data: { ok: false, error: { code: err.code, message: err.message } },
      });
    }
    this.raiseError(err);
  }

  private onData(chunk: string): void {
    this.buffer += chunk;
    let nl: number;
    while ((nl = this.buffer.indexOf("\n")) !== -1) {
      const line = this.buffer.slice(0, nl);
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
  }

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
      this.socket.write(JSON.stringify(env) + "\n");
    });
  }

  getStation(): Promise<StationDocument> {
    return this.request<StationDocument>("get_station");
  }

  authorise(fuellingPoint: string, userId?: string, preset: Preset = { kind: "none" },
            nozzle?: string): Promise<AcceptedResult> {
    const data: Record<string, unknown> =
      { fuelling_point: fuellingPoint, preset };
    // the id schema requires minLength 1; an absent user id is
    // omitted, never sent as an empty string
    if (userId) data.user_id = userId;
    if (nozzle !== undefined) data.nozzle = nozzle;
    return this.request<AcceptedResult>("authorise", data);
  }

  stop(fuellingPoint: string): Promise<AcceptedResult> {
    return this.request<AcceptedResult>("stop", { fuelling_point: fuellingPoint });
  }

  clear(fuellingPoint: string): Promise<AcceptedResult> {
    return this.request<AcceptedResult>("clear", { fuelling_point: fuellingPoint });
  }

  setPrice(productId: string, unitPriceMinor: number): Promise<AcceptedResult> {
    return this.request<AcceptedResult>("set_price", { product_id: productId, unit_price_minor: unitPriceMinor });
  }

  totals(nozzle: string): Promise<TotalsResult> {
    return this.request<TotalsResult>("get_totals", { nozzle });
  }
}
