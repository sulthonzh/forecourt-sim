// HTTP client for the control plane (QA only: no authentication,
// never expose it beyond the host).

export interface ClockState {
  now: string;
  nanos: number;
  mode: string;
  speed: number;
  seed: number;
}

export interface ControlError extends Error {
  status: number;
  body: { error?: { code: string; message: string } };
}

export class ControlClient {
  constructor(private readonly base: string) {
    this.base = base.replace(/\/$/, "");
  }

  private async call<T>(method: string, path: string, body?: unknown): Promise<T> {
    const resp = await fetch(this.base + path, {
      method,
      headers: { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const parsed = (await resp.json()) as T & { error?: { code: string; message: string } };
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

  oracle(): Promise<{ tanks: unknown[] }> {
    return this.call("GET", "/oracle");
  }

  action(body: Record<string, unknown>): Promise<{ accepted: boolean }> {
    return this.call("POST", "/actions", body);
  }

  setFault(type: string, on: boolean): Promise<{ faults: Record<string, boolean> }> {
    return this.call("POST", "/faults", { type, on });
  }

  snapshot(name = ""): Promise<{ id: string; ts: string; clock_nanos: number }> {
    return this.call("POST", "/snapshots", { name });
  }

  reset(snapshotId = ""): Promise<Record<string, unknown>> {
    return this.call("POST", "/reset", { snapshot_id: snapshotId });
  }
}
