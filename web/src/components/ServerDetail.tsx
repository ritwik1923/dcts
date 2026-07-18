import { useEffect, useState } from "react";
import { api } from "../api/client";
import { usePoll } from "../hooks/usePoll";
import type { Twin } from "../types";
import { statusFor, styleFor } from "../lib/status";
import MetricsPanel from "./MetricsPanel";
import ConstraintsPanel from "./ConstraintsPanel";
import ActionHistory from "./ActionHistory";
import TopologyPanel from "./TopologyPanel";
import AISuggestionPanel from "./AISuggestionPanel";
import { AssetRegistry, type Level } from "../lib/domain";

interface Props {
  assetId: string;
  onClose: () => void;
  onDeleted: () => void;
}

// Build telemetry readings for a level, matched to the asset's type so each node's real
// metrics populate (and the live monitor isn't blank).
function readingsFor(level: Level, type: string): [string, number, string][] {
  return AssetRegistry.getFactory(type).createSimulator().getSimulationRanges(level);
}

// sendBurst pushes several timestamped rounds so the analysis window (30 points)
// fills and the optimizer re-evaluates the graph on the next cycle.
async function sendBurst(target: string, readings: [string, number, string][], rounds: number) {
  const base = Date.now() - rounds * 1000;
  const calls: Promise<unknown>[] = [];
  for (let i = 0; i < rounds; i++) {
    const ts = new Date(base + i * 1000).toISOString();
    for (const [m, v, u] of readings) {
      const jit = +(v * (1 + (Math.random() - 0.5) * 0.04)).toFixed(2);
      calls.push(api.sendTestTelemetry(target, m, jit, u, ts));
    }
  }
  await Promise.all(calls);
}

// How often the sustained stream re-sends the selected level's telemetry.
const STREAM_INTERVAL_MS = 5000;

export default function ServerDetail({ assetId, onClose, onDeleted }: Props) {
  const { data: twin, error } = usePoll<Twin>(() => api.getTwin(assetId), 3000, [assetId]);
  const assetType = twin?.type ?? "server";

  const [busy, setBusy] = useState(false);
  // The selected workload level streams continuously until switched or stopped.
  const [activeLevel, setActiveLevel] = useState<Level | null>(null);

  // Keep streaming the selected level's telemetry on an interval. Switching level
  // restarts the stream; Stop (activeLevel = null) ends it. Cleanup also fires when
  // the panel closes, so we never leak an interval.
  useEffect(() => {
    if (!activeLevel) return;
    let inFlight = false;
    const stream = async () => {
      if (inFlight) return; // skip a tick if the previous burst is still sending
      inFlight = true;
      try {
        await sendBurst(assetId, readingsFor(activeLevel, assetType), 8);
      } catch {
        /* transient failure; the next tick retries */
      } finally {
        inFlight = false;
      }
    };
    void stream(); // fire immediately so pressing a level is felt at once
    const t = setInterval(stream, STREAM_INTERVAL_MS);
    return () => clearInterval(t);
  }, [activeLevel, assetId, assetType]);

  // Fault THIS asset, whatever its type: a pump's outlet collapses vs intake (blockage),
  // a PDU's outtake collapses vs intake (delivery fault), or a server is driven into a
  // critical overheat. If this asset supplies any servers, those targets are nudged so
  // they re-analyse and react (fail over to a backup, alert, or schedule maintenance).
  async function degrade() {
    setBusy(true);
    try {
      const readings = AssetRegistry.getFactory(assetType).createSimulator().getDegradationReadings();
      await sendBurst(assetId, readings, 8);
      // Propagate the fault to connected assets: a failing pump/PDU degrades the servers
      // it feeds, so push those targets into a high-stress (hot / power-strained) state.
      // Their next analysis then both detects the supply degradation AND sees the rising
      // load, and responds — failing over to a backup, alerting, scheduling maintenance.
      if (assetType === "water-pump" || assetType === "pdu") {
        try {
          const dc = await api.getDataCenter();
          const targets = [
            ...new Set(dc.edges.filter((e) => e.supply_asset_id === assetId).map((e) => e.target_asset_id)),
          ];
          await Promise.all(targets.map((t) => sendBurst(t, readingsFor("high", "server"), 8)));
        } catch {
          /* no topology / offline — the target's own stream will pick it up next cycle */
        }
      }
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (!confirm(`Delete ${assetId}? This removes its twin and telemetry references.`)) return;
    try {
      await api.deleteAsset(assetId);
      onDeleted();
    } catch (e) {
      alert(`Delete failed: ${e instanceof Error ? e.message : e}`);
    }
  }

  const status = twin ? statusFor(twin.type, twin.current_metrics) : "normal";
  const s = styleFor(status);

  return (
    <div className="fixed inset-0 z-40 overflow-y-auto bg-slate-100">
      <div className="mx-auto max-w-7xl p-6">
        <div className="mb-4 flex items-center justify-between">
          <button onClick={onClose} className="text-sm font-medium text-indigo-600 hover:underline">
            ← Back to dashboard
          </button>
          <div className="flex flex-wrap items-center gap-2">
            <span className="flex items-center text-xs font-medium text-slate-500">Workload:</span>
            <button
              onClick={() => setActiveLevel("low")}
              className={`rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 ${activeLevel === "low" ? "ring-2 ring-slate-900 ring-offset-1" : ""}`}
            >
              Low
            </button>
            <button
              onClick={() => setActiveLevel("mid")}
              className={`rounded-md bg-amber-500 px-3 py-1.5 text-sm font-medium text-white hover:bg-amber-400 ${activeLevel === "mid" ? "ring-2 ring-slate-900 ring-offset-1" : ""}`}
            >
              Mid
            </button>
            <button
              onClick={() => setActiveLevel("high")}
              className={`rounded-md bg-orange-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-orange-500 ${activeLevel === "high" ? "ring-2 ring-slate-900 ring-offset-1" : ""}`}
            >
              High
            </button>
            <button
              onClick={() => setActiveLevel(null)}
              disabled={!activeLevel}
              className="rounded-md border border-slate-300 bg-white px-3 py-1.5 text-sm font-medium text-slate-700 hover:bg-slate-50 disabled:opacity-40"
            >
              Stop
            </button>
            {activeLevel && (
              <span className="flex items-center gap-1 text-xs font-medium text-slate-500">
                <span className="h-2 w-2 animate-pulse rounded-full bg-emerald-500" />
                streaming {activeLevel}
              </span>
            )}
            <button
              onClick={degrade}
              disabled={busy}
              title="Inject a fault into this asset (and make anything it feeds react)"
              className="rounded-md border border-amber-400 bg-white px-3 py-1.5 text-sm font-medium text-amber-700 hover:bg-amber-50 disabled:opacity-50"
            >
              Degrade
            </button>
            <button
              onClick={remove}
              className="rounded-md border border-red-300 bg-white px-3 py-1.5 text-sm font-medium text-red-600 hover:bg-red-50"
            >
              Delete
            </button>
          </div>
        </div>

        {error && <p className="text-red-600">Failed to load: {error}</p>}
        {!twin ? (
          <p className="text-slate-500">Loading…</p>
        ) : (
          <div className="flex flex-col gap-4 lg:flex-row lg:items-start">
            <div className="min-w-0 flex-1 space-y-4">
              <section className="rounded-xl border border-slate-200 bg-white p-4">
                <div className="flex items-center justify-between">
                  <div>
                    <h2 className="text-xl font-semibold text-slate-900">{twin.asset_id}</h2>
                    <p className="text-sm text-slate-500">
                      {twin.type} · {twin.location}
                    </p>
                  </div>
                  <span className={`flex items-center gap-2 text-sm font-medium ${s.text}`}>
                    <span className={`h-3 w-3 rounded-full ${s.dot}`} /> {s.label}
                  </span>
                </div>
                <div className="mt-2 text-xs text-slate-400">
                  Window {twin.window_state.points_in_window}/{twin.window_state.window_full_at} ·
                  last update {new Date(twin.last_updated_timestamp).toLocaleTimeString()}
                  {twin.window_state.is_dirty && " · analysis pending"}
                </div>
              </section>

              {AssetRegistry.getFactory(assetType).createTopology().supportsTopologyView() ? (
                <TopologyPanel assetId={assetId} />
              ) : (
                <div className="py-12 text-center text-sm text-slate-400">
                  Topology map is not available for supply nodes.
                </div>
              )}
              <MetricsPanel twin={twin} />
              <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                <ConstraintsPanel twin={twin} />
                <ActionHistory assetId={assetId} />
              </div>
            </div>

            <aside className="lg:w-96 lg:shrink-0">
              <div className="lg:sticky lg:top-6">
                <AISuggestionPanel assetId={assetId} />
              </div>
            </aside>
          </div>
        )}
      </div>
    </div>
  );
}
