import {
  Area,
  AreaChart,
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import type { MetricKey, Twin } from "../types";
import { fmt } from "../lib/status";

function series(twin: Twin, key: MetricKey) {
  return (twin.history_last_30m ?? [])
    .filter((p) => p[key] != null)
    .map((p) => ({
      t: new Date(p.timestamp).toLocaleTimeString(),
      v: p[key] as number,
    }))
    .reverse(); // history comes newest-first; charts read left→right oldest→newest
}

function Stat({ label, value, unit }: { label: string; value: number | null; unit: string }) {
  return (
    <div className="rounded-lg bg-slate-50 p-3 text-center">
      <div className="text-xs text-slate-500">{label}</div>
      <div className="text-lg font-semibold text-slate-800">
        {fmt(value)} <span className="text-xs font-normal text-slate-400">{unit}</span>
      </div>
    </div>
  );
}

import { type ChartDef, AssetRegistry } from "../lib/domain";

// The panel configuration is now encapsulated in the asset profile.

function MetricChart({ twin, def }: { twin: Twin; def: ChartDef }) {
  const data = series(twin, def.key);
  return (
    <div>
      <div className="mb-1 text-xs font-medium text-slate-500">{def.label}</div>
      <ResponsiveContainer width="100%" height={160}>
        {def.kind === "line" ? (
          <LineChart data={data} margin={{ top: 5, right: 8, bottom: 0, left: -20 }}>
            <CartesianGrid strokeDasharray="3 3" stroke="#eef2f7" />
            <XAxis dataKey="t" tick={{ fontSize: 10 }} minTickGap={24} />
            <YAxis tick={{ fontSize: 10 }} domain={["auto", "auto"]} />
            <Tooltip />
            <Line type="monotone" dataKey="v" stroke={def.color} dot={false} strokeWidth={2} />
          </LineChart>
        ) : (
          <AreaChart data={data} margin={{ top: 5, right: 8, bottom: 0, left: -20 }}>
            <CartesianGrid strokeDasharray="3 3" stroke="#eef2f7" />
            <XAxis dataKey="t" tick={{ fontSize: 10 }} minTickGap={24} />
            <YAxis tick={{ fontSize: 10 }} domain={["auto", "auto"]} />
            <Tooltip />
            <Area type="monotone" dataKey="v" stroke={def.color} fill={`${def.color}33`} strokeWidth={2} />
          </AreaChart>
        )}
      </ResponsiveContainer>
    </div>
  );
}

export default function MetricsPanel({ twin }: { twin: Twin }) {
  const m = twin.current_metrics;
  const presenter = AssetRegistry.getFactory(twin.type).createPresenter();
  const stats = presenter.getPanelStats();
  const charts = presenter.getPanelCharts();
  const [c1, c2] = charts;
  const hasHistory = series(twin, c1.key).length > 0 || series(twin, c2.key).length > 0;

  return (
    <section className="rounded-xl border border-slate-200 bg-white p-4">
      <h3 className="mb-3 text-sm font-semibold text-slate-700">Real-time Metrics</h3>

      <div className={`mb-4 grid grid-cols-2 gap-2 ${stats.length >= 5 ? "sm:grid-cols-5" : "sm:grid-cols-4"}`}>
        {stats.map((s) => (
          <Stat key={s.key} label={s.label} value={m[s.key]} unit={s.unit} />
        ))}
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <MetricChart twin={twin} def={c1} />
        <MetricChart twin={twin} def={c2} />
      </div>
      {!hasHistory && (
        <p className="mt-2 text-center text-xs text-slate-400">
          No recent history yet — send telemetry to populate charts.
        </p>
      )}
    </section>
  );
}
