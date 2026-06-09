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

interface StatDef {
  label: string;
  key: MetricKey;
  unit: string;
}
interface ChartDef {
  label: string;
  key: MetricKey;
  kind: "line" | "area";
  color: string;
}

// Which metrics to surface for each asset type, so pumps/PDUs show their real fields
// (intake/outlet/…, power draw) instead of blank server metrics.
function panelFor(type: string): { stats: StatDef[]; charts: [ChartDef, ChartDef] } {
  if (type === "water-pump") {
    return {
      stats: [
        { label: "Intake", key: "water_intake_l_min", unit: "L/min" },
        { label: "Outlet", key: "water_outlet_l_min", unit: "L/min" },
        { label: "Capacity", key: "water_capacity_l_min", unit: "L/min" },
        { label: "Outlet temp", key: "outlet_temp_c", unit: "°C" },
      ],
      charts: [
        { label: "Outlet flow (L/min)", key: "water_outlet_l_min", kind: "line", color: "#0ea5e9" },
        { label: "Outlet temp (°C)", key: "outlet_temp_c", kind: "area", color: "#ef4444" },
      ],
    };
  }
  if (type === "pdu") {
    return {
      stats: [
        { label: "Intake", key: "power_intake_w", unit: "W" },
        { label: "Outtake", key: "power_outtake_w", unit: "W" },
        { label: "Current", key: "current_wattage_w", unit: "W" },
        { label: "Capacity", key: "power_capacity_w", unit: "W" },
      ],
      charts: [
        { label: "Current draw (W)", key: "current_wattage_w", kind: "line", color: "#f59e0b" },
        { label: "Outtake (W)", key: "power_outtake_w", kind: "area", color: "#6366f1" },
      ],
    };
  }
  return {
    stats: [
      { label: "Temperature", key: "temperature_c", unit: "°C" },
      { label: "Power", key: "power_kw", unit: "kW" },
      { label: "Airflow", key: "airflow_m3_h", unit: "m³/h" },
      { label: "Humidity", key: "humidity_pct", unit: "%" },
      { label: "Vibration", key: "vibration_hz", unit: "Hz" },
    ],
    charts: [
      { label: "Temperature (°C)", key: "temperature_c", kind: "line", color: "#ef4444" },
      { label: "Power (kW)", key: "power_kw", kind: "area", color: "#6366f1" },
    ],
  };
}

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
  const { stats, charts } = panelFor(twin.type);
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
