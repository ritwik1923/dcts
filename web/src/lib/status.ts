import type { CurrentMetrics, TopoNode } from "../types";

// Per-type safe limits mirror the seeded physics_models (data-model.md). Used for the
// dashboard status badge; the detail view uses the asset's real constraints from /twin.
export const TYPE_LIMITS: Record<string, { temp: number; power: number; airflow: number }> = {
  server: { temp: 85, power: 5.0, airflow: 9000 },
  "hvac-cooler": { temp: 78, power: 6.0, airflow: 12000 },
  pdu: { temp: 80, power: 8.0, airflow: 9000 },
  "water-pump": { temp: 95, power: 2.0, airflow: 9000 },
};

export const DEFAULT_LIMITS = { temp: 78, power: 6.0, airflow: 12000 };

export function limitsForType(type: string) {
  return TYPE_LIMITS[type] ?? DEFAULT_LIMITS;
}

export type Status = "normal" | "warning" | "critical";

const STATUS_STYLES: Record<Status, { dot: string; text: string; label: string }> = {
  normal: { dot: "bg-emerald-500", text: "text-emerald-700", label: "Normal" },
  warning: { dot: "bg-amber-500", text: "text-amber-700", label: "Alert" },
  critical: { dot: "bg-red-500", text: "text-red-700", label: "Critical" },
};

export function styleFor(s: Status) {
  return STATUS_STYLES[s];
}

// usage 0..1 -> status; >0.9 critical, >0.8 warning (frontend-plan.md thresholds).
function level(ratio: number): Status {
  if (ratio > 0.9) return "critical";
  if (ratio > 0.8) return "warning";
  return "normal";
}

function worse(a: Status, b: Status): Status {
  const rank: Record<Status, number> = { normal: 0, warning: 1, critical: 2 };
  return rank[a] >= rank[b] ? a : b;
}

// Supply-node health, shared by the dashboard badge (statusFor) and the topology graph
// (nodeStatus). Pumps go critical when outlet flow collapses vs intake (degradation) or
// approaches capacity; PDUs track current draw vs rated capacity.
function coolantStatus(m: CurrentMetrics): Status {
  const intake = m.water_intake_l_min ?? 0;
  const outlet = m.water_outlet_l_min ?? 0;
  const cap = m.water_capacity_l_min ?? 60;
  if (intake > 0 && outlet < 0.6 * intake) return "critical"; // degraded pump
  return cap > 0 ? level(outlet / cap) : "normal";
}

function powerStatus(m: CurrentMetrics): Status {
  const cur = m.current_wattage_w ?? 0;
  const cap = m.power_capacity_w ?? 5000;
  return cap > 0 ? level(cur / cap) : "normal";
}

// statusFor picks the rubric for the asset type: pumps/PDUs use their supply-node
// metrics; servers and coolers use temperature/power vs their limits.
export function statusFor(type: string, m: CurrentMetrics): Status {
  if (type === "water-pump") return coolantStatus(m);
  if (type === "pdu") return powerStatus(m);
  const lim = limitsForType(type);
  let s: Status = "normal";
  if (m.temperature_c != null) s = worse(s, level(m.temperature_c / lim.temp));
  if (m.power_kw != null) s = worse(s, level(m.power_kw / lim.power));
  return s;
}

export function fmt(v: number | null | undefined, digits = 1): string {
  return v == null ? "—" : v.toFixed(digits);
}

export function nodeStatus(node: TopoNode): Status {
  return node.connection_type === "coolant"
    ? coolantStatus(node.current_metrics)
    : powerStatus(node.current_metrics);
}
