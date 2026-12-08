import { Socket } from "node:net";
import type { Envelope, Preset, ResponseData, StationDocument } from "./contract.js";

export class ForecourtError extends Error {
  readonly code: string;
  constructor(code: string, message: string) {
    super(`${code}: ${message}`);
    this.code = code;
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
  private readonly pending = new Map<string, (r: Envelope) => void>();
  private readonly listeners: ((env: Envelope) => void)[] = [];

  constructor(private readonly host: string, private readonly port: number,
              private readonly timeoutMs = 5000) {
    this.socket = new Socket();
    this.socket.setEncoding("utf8");
    this.socket.on("data", (chunk: string) => this.onData(chunk));
  }

  connect(): Promise<void> {
    return new Promise((resolve, reject) => {
      this.socket.once("error", reject);
      this.socket.connect(this.port, this.host, () => resolve());
    });
  }

  close(): void {
    this.socket.destroy();
  }

  onEvent(handler: (env: Envelope) => void): void {
    this.listeners.push(handler);
  }

  private onData(chunk: string): void {
    this.buffer += chunk;
    let nl = this.buffer.indexOf("\n");
    while (nl !== -1) {
      const env = JSON.parse(this.buffer.slice(0, nl)) as Envelope;
      this.buffer = this.buffer.slice(nl + 1);
      if (env.id !== undefined && this.pending.has(env.id)) {
        this.pending.get(env.id)!(env);
        this.pending.delete(env.id);
      } else {
        for (const l of this.listeners) l(env);
      }
      nl = this.buffer.indexOf("\n");
    }
  }

  request<D>(method: string, data: Record<string, unknown> = {}): Promise<D> {
    const id = String(this.nextId++);
    return new Promise<D>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new ForecourtError("timeout", `no response for ${method}`));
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
            nozzle?: string): Promise<object> {
    const data: Record<string, unknown> =
      { fuelling_point: fuellingPoint, preset };
    // the id schema requires minLength 1; an absent user id is
    // omitted, never sent as an empty string
    if (userId !== undefined) data.user_id = userId;
    if (nozzle !== undefined) data.nozzle = nozzle;
    return this.request("authorise", data);
  }

  stop(fuellingPoint: string): Promise<object> {
    return this.request("stop", { fuelling_point: fuellingPoint });
  }

  clear(fuellingPoint: string): Promise<object> {
    return this.request("clear", { fuelling_point: fuellingPoint });
  }

  setPrice(productId: string, unitPriceMinor: number): Promise<object> {
    return this.request("set_price", { product_id: productId, unit_price_minor: unitPriceMinor });
  }

  totals(nozzle: string): Promise<{ nozzle: string; volume_total_ml: number; amount_total_minor: number }> {
    return this.request("get_totals", { nozzle });
  }
}
