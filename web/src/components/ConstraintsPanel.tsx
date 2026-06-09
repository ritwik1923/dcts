import type { Twin } from "../types";
import { limitsForType } from "../lib/status";

function Bar({ label, value, max, unit, digits = 0 }: {
  label: string;
  value: number | null;
  max: number;
  unit: string;
  digits?: number;
}) {
  const pct = value == null ? 0 : Math.min(100, (value / max) * 100);
  const color = pct > 90 ? "bg-red-500" : pct > 80 ? "bg-amber-500" : "bg-emerald-500";
  return (
    <div>
      <div className="flex justify-between text-sm">
        <span className="text-slate-600">{label}</span>
        <span className="text-slate-800">
          {value == null ? "—" : value.toFixed(digits)} / {max} {unit}{" "}
          <span className="text-slate-400">({pct.toFixed(0)}%)</span>
        </span>
      </div>
      <div className="mt-1 h-2 w-full overflow-hidden rounded-full bg-slate-200">
        <div className={`h-full ${color}`} style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}

export default function ConstraintsPanel({ twin }: { twin: Twin }) {
  const m = twin.current_metrics;
  const c = twin.constraints;
  const lim = limitsForType(twin.type);
  return (
    <section className="rounded-xl border border-slate-200 bg-white p-4">
      <h3 className="mb-3 text-sm font-semibold text-slate-700">Constraints &amp; Limits</h3>
      <div className="space-y-3">
        <Bar label="Temperature" value={m.temperature_c} max={c.temp_max_c} unit="°C" digits={1} />
        <Bar label="Power" value={m.power_kw} max={c.power_max_kw} unit="kW" digits={2} />
        <Bar label="Airflow" value={m.airflow_m3_h} max={lim.airflow} unit="m³/h" />
        <Bar label="Humidity" value={m.humidity_pct} max={c.humidity_max_pct} unit="%" />
      </div>
      <div className="mt-4 space-y-1 border-t border-slate-100 pt-3 text-xs">
        <div className="text-amber-700">
          ⚠️ Warning when a metric exceeds 80% of its limit
        </div>
        <div className="text-red-700">🔴 Critical above 90% — physics gate guards actuation</div>
        <div className="text-slate-500">PUE target: {c.pue_target}</div>
      </div>
    </section>
  );
}
