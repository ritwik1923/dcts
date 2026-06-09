import type { TwinSummary } from "../types";
import { fmt, limitsForType, statusFor, styleFor } from "../lib/status";

interface Props {
  twin: TwinSummary;
  onOpen: (id: string) => void;
}

function metricBadge(value: number | null, max: number, unit: string) {
  if (value == null) return <span className="text-slate-400">— {unit}</span>;
  const ratio = value / max;
  const cls =
    ratio > 0.9 ? "text-red-600" : ratio > 0.8 ? "text-amber-600" : "text-emerald-600";
  const mark = ratio > 0.9 ? "🔴" : ratio > 0.8 ? "⚠️" : "✓";
  return (
    <span className={cls}>
      {fmt(value)} {unit} {mark}
    </span>
  );
}

export default function ServerCard({ twin, onOpen }: Props) {
  const lim = limitsForType(twin.type);
  const status = statusFor(twin.type, twin.current_metrics);
  const s = styleFor(status);
  const m = twin.current_metrics;

  return (
    <button
      onClick={() => onOpen(twin.asset_id)}
      className="flex flex-col rounded-xl border border-slate-200 bg-white p-4 text-left shadow-sm transition hover:shadow-md"
    >
      <div className="flex items-start justify-between">
        <div>
          <div className="font-semibold text-slate-900">{twin.asset_id}</div>
          <div className="text-xs text-slate-500">{twin.type}</div>
        </div>
        <span className={`flex items-center gap-1.5 text-xs font-medium ${s.text}`}>
          <span className={`h-2.5 w-2.5 rounded-full ${s.dot}`} /> {s.label}
        </span>
      </div>
      <div className="mt-2 truncate text-xs text-slate-400" title={twin.location}>
        {twin.location}
      </div>
      <div className="mt-3 space-y-1 text-sm">
        <div className="flex justify-between">
          <span className="text-slate-500">Temp</span>
          {metricBadge(m.temperature_c, lim.temp, "°C")}
        </div>
        <div className="flex justify-between">
          <span className="text-slate-500">Power</span>
          {metricBadge(m.power_kw, lim.power, "kW")}
        </div>
        <div className="flex justify-between">
          <span className="text-slate-500">Airflow</span>
          <span className="text-slate-700">{fmt(m.airflow_m3_h, 0)} m³/h</span>
        </div>
      </div>
      <div className="mt-3 text-right text-xs font-medium text-indigo-600">
        View Details →
      </div>
    </button>
  );
}
