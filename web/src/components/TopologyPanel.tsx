import { useState } from "react";
import { api } from "../api/client";
import { usePoll } from "../hooks/usePoll";
import type { Topology, TopoNode } from "../types";
import { fmt, nodeStatus } from "../lib/status";

// Fixed-layout SVG topology map. The target (server) sits centre; coolant supply nodes
// (water pumps) render left, power supply nodes (PDUs) right. Active edges are solid,
// registered backups are dashed. Node fill tracks status (green/amber/red).

const W = 620;
const H = 300;
const NODE_W = 116;
const NODE_H = 56;

const STATUS_FILL: Record<string, { fill: string; stroke: string }> = {
  normal: { fill: "#d1fae5", stroke: "#10b981" },
  warning: { fill: "#fef3c7", stroke: "#f59e0b" },
  critical: { fill: "#fee2e2", stroke: "#ef4444" },
};

interface Placed {
  node: TopoNode;
  x: number; // top-left
  y: number;
}

function column(nodes: TopoNode[], x: number): Placed[] {
  const top = 30;
  const span = H - 60 - NODE_H;
  const step = nodes.length > 1 ? span / (nodes.length - 1) : 0;
  return nodes.map((node, i) => ({
    node,
    x,
    y: nodes.length === 1 ? (H - NODE_H) / 2 : top + i * step,
  }));
}

function NodeBox({ p, selected, onClick }: { p: Placed; selected: boolean; onClick: () => void }) {
  const s = STATUS_FILL[nodeStatus(p.node)];
  const cx = p.x + NODE_W / 2;
  return (
    <g onClick={onClick} className="cursor-pointer">
      <rect
        x={p.x}
        y={p.y}
        width={NODE_W}
        height={NODE_H}
        rx={8}
        fill={s.fill}
        stroke={selected ? "#4f46e5" : s.stroke}
        strokeWidth={selected ? 3 : 2}
      />
      <text x={cx} y={p.y + 22} textAnchor="middle" className="fill-slate-800 text-[12px] font-semibold">
        {p.node.asset_id}
      </text>
      <text x={cx} y={p.y + 40} textAnchor="middle" className="fill-slate-500 text-[10px]">
        {p.node.active ? "active" : "backup"} · {p.node.connection_type}
      </text>
    </g>
  );
}

function Stat({ label, v, unit }: { label: string; v: number | null | undefined; unit: string }) {
  return (
    <div className="rounded-md bg-slate-50 p-2 text-center">
      <div className="text-[10px] text-slate-500">{label}</div>
      <div className="text-sm font-semibold text-slate-800">
        {fmt(v)} <span className="text-[10px] font-normal text-slate-400">{unit}</span>
      </div>
    </div>
  );
}

function NodeDetail({ node }: { node: TopoNode }) {
  const m = node.current_metrics;
  return (
    <div className="mt-3 rounded-lg border border-slate-200 p-3">
      <div className="mb-2 text-xs font-semibold text-slate-700">
        {node.asset_id} <span className="font-normal text-slate-400">· {node.type}</span>
      </div>
      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
        {node.connection_type === "coolant" ? (
          <>
            <Stat label="Intake" v={m.water_intake_l_min} unit="L/min" />
            <Stat label="Outlet" v={m.water_outlet_l_min} unit="L/min" />
            <Stat label="Capacity" v={m.water_capacity_l_min} unit="L/min" />
            <Stat label="Outlet temp" v={m.outlet_temp_c} unit="°C" />
          </>
        ) : (
          <>
            <Stat label="Intake" v={m.power_intake_w} unit="W" />
            <Stat label="Outtake" v={m.power_outtake_w} unit="W" />
            <Stat label="Current" v={m.current_wattage_w} unit="W" />
            <Stat label="Capacity" v={m.power_capacity_w} unit="W" />
          </>
        )}
      </div>
    </div>
  );
}

export default function TopologyPanel({ assetId }: { assetId: string }) {
  const { data: topo, refresh } = usePoll<Topology>(() => api.getTopology(assetId), 3000, [assetId]);
  const [selected, setSelected] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  async function initDemo() {
    setBusy(true);
    try {
      const supplies = [
        { id: "wp1", type: "water-pump" },
        { id: "wp2", type: "water-pump" },
        { id: "pdu1", type: "pdu" },
        { id: "pdu2", type: "pdu" },
      ];
      for (const s of supplies) {
        try {
          await api.createAsset({ asset_id: s.id, type: s.type, location: "demo-rack", metadata: {} });
        } catch {
          /* already registered — ignore */
        }
      }
      await api.setTopology(assetId, [
        { supply_asset_id: "wp1", connection_type: "coolant", active: true },
        { supply_asset_id: "pdu1", connection_type: "power", active: true },
        { supply_asset_id: "wp2", connection_type: "coolant", active: false },
        { supply_asset_id: "pdu2", connection_type: "power", active: false },
      ]);
      refresh();
    } finally {
      setBusy(false);
    }
  }

  const all: TopoNode[] = [...(topo?.connected ?? []), ...(topo?.available ?? [])];
  const empty = all.length === 0;

  const coolant = column(all.filter((n) => n.connection_type === "coolant"), 20);
  const power = column(all.filter((n) => n.connection_type === "power"), W - 20 - NODE_W);
  const serverX = (W - NODE_W) / 2;
  const serverY = (H - NODE_H) / 2;
  const serverCx = serverX + NODE_W / 2;
  const serverCy = serverY + NODE_H / 2;

  return (
    <section className="rounded-xl border border-slate-200 bg-white p-4">
      <div className="mb-3 flex items-center justify-between">
        <h3 className="text-sm font-semibold text-slate-700">Resource Topology</h3>
        {empty && (
          <button
            onClick={initDemo}
            disabled={busy}
            className="rounded-md bg-indigo-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {busy ? "Setting up…" : "Initialize demo graph (WP1/WP2 · PDU1/PDU2)"}
          </button>
        )}
      </div>

      {empty ? (
        <p className="py-6 text-center text-sm text-slate-400">
          No supply nodes mapped yet. Initialize the demo graph to connect water pumps and PDUs.
        </p>
      ) : (
        <>
          <svg viewBox={`0 0 ${W} ${H}`} className="w-full" style={{ maxHeight: 320 }}>
            {/* edges first (under nodes) */}
            {[...coolant, ...power].map((p) => {
              const fromX = p.x < serverX ? p.x + NODE_W : p.x;
              const fromY = p.y + NODE_H / 2;
              return (
                <line
                  key={`e-${p.node.asset_id}`}
                  x1={fromX}
                  y1={fromY}
                  x2={serverCx}
                  y2={serverCy}
                  stroke={p.node.active ? "#475569" : "#94a3b8"}
                  strokeWidth={p.node.active ? 2.5 : 1.5}
                  strokeDasharray={p.node.active ? undefined : "6 4"}
                />
              );
            })}

            {/* server (target) */}
            <rect x={serverX} y={serverY} width={NODE_W} height={NODE_H} rx={8} fill="#312e81" />
            <text x={serverCx} y={serverCy - 2} textAnchor="middle" className="fill-white text-[12px] font-semibold">
              {topo?.target?.asset_id ?? assetId}
            </text>
            <text x={serverCx} y={serverCy + 14} textAnchor="middle" className="fill-indigo-200 text-[10px]">
              {topo?.target?.type ?? "server"}
            </text>

            {[...coolant, ...power].map((p) => (
              <NodeBox
                key={p.node.asset_id}
                p={p}
                selected={selected === p.node.asset_id}
                onClick={() => setSelected(p.node.asset_id)}
              />
            ))}
          </svg>

          <div className="mt-1 flex flex-wrap items-center gap-4 text-[11px] text-slate-500">
            <span className="flex items-center gap-1">
              <svg width="22" height="6">
                <line x1="0" y1="3" x2="22" y2="3" stroke="#475569" strokeWidth="2.5" />
              </svg>
              active connection
            </span>
            <span className="flex items-center gap-1">
              <svg width="22" height="6">
                <line x1="0" y1="3" x2="22" y2="3" stroke="#94a3b8" strokeWidth="1.5" strokeDasharray="6 4" />
              </svg>
              available backup
            </span>
            <span>● green normal · amber nearing capacity · red critical/degraded</span>
          </div>

          {selected && all.find((n) => n.asset_id === selected) && (
            <NodeDetail node={all.find((n) => n.asset_id === selected)!} />
          )}
        </>
      )}
    </section>
  );
}
