// Thin fetch wrapper. All calls go through /api, which the Go server serves (and the
// Vite dev server proxies to :8080).
import type { Asset, Command, ConnectionType, DataCenter, Topology, Twin, TwinSummary } from "../types";

export interface EdgeInput {
  supply_asset_id: string;
  connection_type: ConnectionType;
  active: boolean;
}

const BASE = "/api";

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  headers.set("Content-Type", "application/json");
  if (!headers.has("X-Correlation-ID")) {
    headers.set("X-Correlation-ID", crypto.randomUUID());
  }

  const res = await fetch(BASE + path, {
    ...init,
    headers,
  });
  if (!res.ok) {
    let detail = res.statusText;
    try {
      const body = await res.json();
      detail = body.details || body.error || detail;
    } catch {
      /* non-JSON error body */
    }
    throw new Error(detail);
  }
  if (res.status === 204) return undefined as T;
  return res.json() as Promise<T>;
}

export const api = {
  listTwins: () =>
    req<{ assets: TwinSummary[] }>("/twins").then((r) => r.assets ?? []),
  getTwin: (id: string) =>
    req<Twin>(`/assets/${id}/twin?include_history=true`),
  createAsset: (a: Asset) =>
    req<{ asset_id: string }>("/assets", { method: "POST", body: JSON.stringify(a) }),
  deleteAsset: (id: string) =>
    req<void>(`/assets/${id}`, { method: "DELETE" }),
  listCommands: (assetId: string, limit = 10) =>
    req<{ commands: Command[] }>(
      `/action_commands?asset_id=${assetId}&limit=${limit}`
    ).then((r) => r.commands ?? []),
  approve: (id: string, notes: string) =>
    req<void>(`/action_commands/${id}/approve`, {
      method: "POST",
      body: JSON.stringify({ notes }),
    }),
  reject: (id: string, reason: string) =>
    req<void>(`/action_commands/${id}/reject`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    }),
  sendTestTelemetry: (
    id: string,
    metric_type: string,
    value: number,
    unit: string,
    timestamp: string = new Date().toISOString()
  ) =>
    req<unknown>(`/test/telemetry/${id}`, {
      method: "POST",
      body: JSON.stringify({ metric_type, value, unit, timestamp }),
    }),
  getDataCenter: () => req<DataCenter>("/topology"),
  getTopology: (id: string) => req<Topology>(`/assets/${id}/topology`),
  setTopology: (id: string, edges: EdgeInput[]) =>
    req<Topology>(`/assets/${id}/topology`, {
      method: "POST",
      body: JSON.stringify({ edges }),
    }),
  // Unplug one supply node from a target (removes the edge; keeps both assets).
  unmap: (targetId: string, supplyId: string) =>
    req<void>(`/assets/${targetId}/topology/${supplyId}`, { method: "DELETE" }),
};
