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

interface Props {
  assetId: string;
  onClose: () => void;
  onDeleted: () => void;
}

type Level = "high" | "mid" | "low";
type Band = Record<string, [number, number]>;

const pick = ([lo, hi]: [number, number]) => lo + Math.random() * (hi - lo);

// Telemetry bands per workload level, by asset type. High pushes a node toward its
// limits (AI connects backups); low brings it down (AI prunes redundant backups).
const SERVER_RANGES: Record<Level, Band> = {
  high: { temperature: [86, 95], power: [4.7, 5.6], airflow: [7500, 9000], humidity: [65, 80], vibration: [170, 220], workload: [85, 99] },
  mid: { temperature: [70, 80], power: [3.5, 4.4], airflow: [6500, 8500], humidity: [50, 65], vibration: [120, 180], workload: [50, 70] },
  low: { temperature: [55, 68], power: [1.0, 2.2], airflow: [5500, 7000], humidity: [40, 55], vibration: [80, 130], workload: [10, 30] },
};

// Pumps: a healthy pump keeps outlet ≈ intake (status flags outlet < 0.6·intake as
// degraded) and outlet under the ~60 L/min capacity. High nears capacity.
const PUMP_RANGES: Record<Level, Band> = {
  high: { water_intake: [50, 58], water_outlet: [48, 53], water_capacity: [60, 60], outlet_temp: [44, 50] },
  mid: { water_intake: [34, 42], water_outlet: [33, 40], water_capacity: [60, 60], outlet_temp: [38, 44] },
  low: { water_intake: [18, 26], water_outlet: [17, 25], water_capacity: [60, 60], outlet_temp: [30, 36] },
};

// PDUs: current draw vs the ~5000 W rated capacity drives status. High nears capacity.
const PDU_RANGES: Record<Level, Band> = {
  high: { power_intake: [4300, 4600], power_outtake: [4100, 4400], current_wattage: [4100, 4450], power_capacity: [5000, 5000] },
  mid: { power_intake: [2900, 3400], power_outtake: [2800, 3300], current_wattage: [2800, 3300], power_capacity: [5000, 5000] },
  low: { power_intake: [1400, 1900], power_outtake: [1300, 1800], current_wattage: [1400, 1800], power_capacity: [5000, 5000] },
};

// Build telemetry readings for a level, matched to the asset's type so each node's real
// metrics populate (and the live monitor isn't blank).
function readingsFor(level: Level, type: string): [string, number, string][] {
  if (type === "water-pump") {
    const r = PUMP_RANGES[level];
    return [
      ["water_intake", pick(r.water_intake), "l/min"],
      ["water_outlet", pick(r.water_outlet), "l/min"],
      ["water_capacity", pick(r.water_capacity), "l/min"],
      ["outlet_temp", pick(r.outlet_temp), "celsius"],
    ];
  }
  if (type === "pdu") {
    const r = PDU_RANGES[level];
    return [
      ["power_intake", pick(r.power_intake), "w"],
      ["power_outtake", pick(r.power_outtake), "w"],
      ["current_wattage", pick(r.current_wattage), "w"],
      ["power_capacity", pick(r.power_capacity), "w"],
    ];
  }
  const r = SERVER_RANGES[level];
  return [
    ["temperature", pick(r.temperature), "celsius"],
    ["power", pick(r.power), "kw"],
    ["airflow", pick(r.airflow), "m3/h"],
    ["humidity", pick(r.humidity), "percent"],
    ["vibration", pick(r.vibration), "hz"],
    ["workload", pick(r.workload), "percent"],
  ];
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
      let readings: [string, number, string][];
      if (assetType === "water-pump") {
        readings = [
          ["water_intake", 52, "l/min"],
          ["water_outlet", 18, "l/min"],
          ["water_capacity", 60, "l/min"],
          ["outlet_temp", 46, "celsius"],
        ];
      } else if (assetType === "pdu") {
        readings = [
          ["power_intake", 4500, "w"],
          ["power_outtake", 1500, "w"],
          ["current_wattage", 4400, "w"],
          ["power_capacity", 5000, "w"],
        ];
      } else {
        // Server (or anything else): push it past its thermal/power limits.
        readings = [
          ["temperature", 96, "celsius"],
          ["power", 5.4, "kw"],
          ["airflow", 9000, "m3/h"],
          ["humidity", 80, "percent"],
          ["vibration", 215, "hz"],
          ["workload", 99, "percent"],
        ];
      }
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

              <TopologyPanel assetId={assetId} />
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
