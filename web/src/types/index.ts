// Mirrors the Go backend JSON (docs/phase1/api.md). Kept intentionally small.

export type MetricKey =
  | "temperature_c"
  | "humidity_pct"
  | "airflow_m3_h"
  | "vibration_hz"
  | "power_kw"
  | "workload_pct"
  // Water-pump supply-node metrics.
  | "water_intake_l_min"
  | "water_outlet_l_min"
  | "water_capacity_l_min"
  | "outlet_temp_c"
  // PDU supply-node metrics.
  | "power_intake_w"
  | "power_outtake_w"
  | "current_wattage_w"
  | "power_capacity_w";

export type CurrentMetrics = Record<MetricKey, number | null>;

export type ConnectionType = "coolant" | "power";

export interface TopoNode {
  asset_id: string;
  type: string;
  connection_type: ConnectionType;
  active: boolean;
  current_metrics: CurrentMetrics;
}

export interface Topology {
  connected: TopoNode[];
  available: TopoNode[];
  target?: { asset_id: string; type: string; location: string };
}

// Data-centre-wide graph (GET /topology): every asset, every edge, recent AI commands.
export interface DCNode {
  asset_id: string;
  type: string;
  location: string;
  current_metrics: CurrentMetrics;
  is_dirty: boolean;
}

export interface DCEdge {
  target_asset_id: string;
  supply_asset_id: string;
  connection_type: ConnectionType;
  active: boolean;
}

export interface DataCenter {
  nodes: DCNode[];
  edges: DCEdge[];
  commands: Command[];
}

export interface Asset {
  asset_id: string;
  type: string;
  location: string;
  metadata?: Record<string, unknown>;
}

export interface TwinSummary {
  asset_id: string;
  type: string;
  location: string;
  current_metrics: CurrentMetrics;
  last_updated_timestamp: string;
  is_dirty: boolean;
}

export interface Constraints {
  temp_max_c: number;
  humidity_max_pct: number;
  power_max_kw: number;
  pue_target: number;
}

export interface WindowState {
  points_in_window: number;
  window_full_at: number;
  is_dirty: boolean;
}

export type HistoryPoint = { timestamp: string } & Partial<Record<MetricKey, number>>;

export interface Twin {
  asset_id: string;
  type: string;
  location: string;
  current_metrics: CurrentMetrics;
  last_updated_timestamp: string;
  constraints: Constraints;
  window_state: WindowState;
  history_last_30m?: HistoryPoint[];
  topology?: Topology;
}

export interface ProposedAction {
  action_type: string;
  target_value: number | null;
  rationale: string | null;
  severity?: string;
  resource_id?: string;
  connection_type?: string;
  proposal_id?: string;
}

export interface Command {
  command_id: string;
  asset_id: string;
  analysis_id: string;
  proposed_action: ProposedAction;
  physics_verdict: { pass: boolean; confidence?: number; reason?: string } | null;
  status: "Pending" | "Approved" | "Rejected";
  rejection_reason: string | null;
  operator_notes: string | null;
  llm_turns: number | null;
  cycle_duration_seconds: number | null;
  created_at: string;
  dispatched_at: string | null;
}
