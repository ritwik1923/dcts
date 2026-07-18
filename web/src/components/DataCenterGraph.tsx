import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import { usePoll } from "../hooks/usePoll";
import type { Command, ConnectionType, DataCenter, DCNode } from "../types";
import { nodeStatus, statusFor, type Status } from "../lib/status";
import { AssetRegistry } from "../lib/domain";
import TopologyMapper from "./TopologyMapper";
import CommandDetailDialog from "./CommandDetailDialog";

// Whole-data-centre orchestration graph: servers centre, water pumps left, PDUs right.
// Solid edge = active connection, dashed = standby backup. Edges and node colors animate
// as telemetry rises and the AI connects / disconnects / fails over resources.

const W = 760;
const NW = 140;
const NH = 58;
const GAP = 26;
const PAD = 24;

const STATUS_FILL: Record<Status, { fill: string; stroke: string }> = {
  normal: { fill: "#d1fae5", stroke: "#10b981" },
  warning: { fill: "#fef3c7", stroke: "#f59e0b" },
  critical: { fill: "#fee2e2", stroke: "#ef4444" },
};

function connForType(type: string): ConnectionType {
  return type === "pdu" ? "power" : "coolant";
}

function nodeColor(n: DCNode, isTarget: boolean): { fill: string; stroke: string } {
  const status: Status = isTarget
    ? statusFor(n.type, n.current_metrics)
    : nodeStatus({ asset_id: n.asset_id, type: n.type, connection_type: connForType(n.type), active: true, current_metrics: n.current_metrics });
  return STATUS_FILL[status];
}

interface Pos {
  x: number;
  y: number;
}

function placeColumn(ids: string[], x: number, totalH: number, pos: Record<string, Pos>) {
  const k = ids.length;
  const blockH = k * NH + (k - 1) * GAP;
  let y = (totalH - blockH) / 2;
  for (const id of ids) {
    pos[id] = { x, y };
    y += NH + GAP;
  }
}

function actionText(c: Command): string {
  const a = c.proposed_action;
  if (a.action_type === "send_alert") return `send_alert(${a.severity ?? "info"})`;
  if (a.action_type === "schedule_maintenance") return `schedule_maintenance(${a.resource_id ?? ""})`;
  if (a.action_type === "connect_resource" || a.action_type === "disconnect_resource")
    return `${a.action_type}(${a.resource_id ?? "?"})`;
  return `${a.action_type}(${a.target_value ?? "—"})`;
}

const BADGE: Record<string, string> = {
  Approved: "bg-emerald-100 text-emerald-700",
  Pending: "bg-amber-100 text-amber-700",
  Rejected: "bg-red-100 text-red-700",
};

function NodeRect({ n, pos, isTarget, dim, flash, onClick }: { n: DCNode; pos: Pos; isTarget: boolean; dim: boolean; flash: boolean; onClick?: () => void }) {
  const c = nodeColor(n, isTarget);
  const m = n.current_metrics;
  const cx = pos.x + NW / 2;
  const line2 = AssetRegistry.getFactory(n.type).createPresenter().getGraphLabel(m);

  return (
    <g onClick={onClick} className={onClick ? "cursor-pointer" : undefined} style={{ opacity: dim ? 0.55 : 1, transition: "opacity .4s" }}>
      <title>Open {n.asset_id}</title>
      {(n.is_dirty || flash) && (
        <rect
          x={pos.x - 4}
          y={pos.y - 4}
          width={NW + 8}
          height={NH + 8}
          rx={11}
          fill="none"
          stroke={flash ? "#4f46e5" : "#818cf8"}
          strokeWidth={2}
          className="animate-pulse"
        />
      )}
      <rect x={pos.x} y={pos.y} width={NW} height={NH} rx={9} fill={isTarget ? "#312e81" : c.fill}
        stroke={isTarget ? "#1e1b4b" : c.stroke} strokeWidth={2} style={{ transition: "fill .5s, stroke .5s" }} />
      <text x={cx} y={pos.y + 22} textAnchor="middle" className={`text-[12px] font-semibold ${isTarget ? "fill-white" : "fill-slate-800"}`}>
        {n.asset_id}
      </text>
      <text x={cx} y={pos.y + 38} textAnchor="middle" className={`text-[10px] ${isTarget ? "fill-indigo-200" : "fill-slate-500"}`}>
        {n.type}
      </text>
      <text x={cx} y={pos.y + 50} textAnchor="middle" className={`text-[9px] ${isTarget ? "fill-indigo-300" : "fill-slate-500"}`}>
        {line2}
      </text>
    </g>
  );
}

export default function DataCenterGraph({ onOpen }: { onOpen: (id: string) => void }) {
  const { data, refresh } = usePoll<DataCenter>(api.getDataCenter, 2500, []);
  const [flashAsset, setFlashAsset] = useState<string | null>(null);
  const [mapping, setMapping] = useState(false);
  const [selectedCmd, setSelectedCmd] = useState<Command | null>(null);
  const lastCmd = useRef<string | null>(null);

  const nodes = data?.nodes ?? [];
  const edges = data?.edges ?? [];
  const commands = data?.commands ?? [];

  // Flash the asset/resource touched by the newest command for a few seconds.
  useEffect(() => {
    const top = commands[0];
    if (top && top.command_id !== lastCmd.current) {
      lastCmd.current = top.command_id;
      const touched = top.proposed_action?.resource_id || top.asset_id;
      setFlashAsset(touched);
      const t = setTimeout(() => setFlashAsset(null), 4000);
      return () => clearTimeout(t);
    }
  }, [commands]);

  const supplyIds = new Set<string>();
  for (const e of edges) supplyIds.add(e.supply_asset_id);
  for (const n of nodes) if (n.type === "water-pump" || n.type === "pdu") supplyIds.add(n.asset_id);

  const byId: Record<string, DCNode> = {};
  for (const n of nodes) byId[n.asset_id] = n;

  const targets = nodes.filter((n) => !supplyIds.has(n.asset_id) && (n.type === "server" || edges.some((e) => e.target_asset_id === n.asset_id)));
  const supplies = nodes.filter((n) => supplyIds.has(n.asset_id));
  const coolant = supplies.filter((n) => connForType(n.type) === "coolant");
  const power = supplies.filter((n) => connForType(n.type) === "power");

  const rows = Math.max(targets.length, coolant.length, power.length, 1);
  const H = PAD * 2 + rows * NH + (rows - 1) * GAP;

  const pos: Record<string, Pos> = {};
  placeColumn(targets.map((n) => n.asset_id), (W - NW) / 2, H, pos);
  placeColumn(coolant.map((n) => n.asset_id), 24, H, pos);
  placeColumn(power.map((n) => n.asset_id), W - NW - 24, H, pos);

  const hasGraph = supplies.length > 0 || edges.length > 0;

  return (
    <div className="p-6">
      <div className="mb-3 flex items-center justify-between">
        <div>
          <h2 className="text-lg font-semibold text-slate-900">Data-Centre Orchestration</h2>
          <p className="text-xs text-slate-500">Live resource graph — click any node to open it (and remove a pump/PDU). The AI connects, fails over, and prunes supply nodes as load changes.</p>
        </div>
        <button
          onClick={() => setMapping(true)}
          className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-indigo-500"
        >
          Configure topology
        </button>
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-[1fr_320px]">
        <section className="rounded-xl border border-slate-200 bg-white p-4">
          {!hasGraph ? (
            <p className="py-10 text-center text-sm text-slate-400">
              No resource graph yet. Click <b>Configure topology</b> to map a server to its water pumps and PDUs.
            </p>
          ) : (
            <svg viewBox={`0 0 ${W} ${H}`} className="w-full">
              {edges.map((e) => {
                const sp = pos[e.supply_asset_id];
                const tp = pos[e.target_asset_id];
                if (!sp || !tp) return null;
                const left = sp.x < tp.x;
                const x1 = left ? sp.x + NW : sp.x;
                const x2 = left ? tp.x : tp.x + NW;
                return (
                  <line
                    key={`${e.target_asset_id}-${e.supply_asset_id}`}
                    x1={x1}
                    y1={sp.y + NH / 2}
                    x2={x2}
                    y2={tp.y + NH / 2}
                    stroke={e.active ? "#475569" : "#cbd5e1"}
                    strokeWidth={e.active ? 2.75 : 1.5}
                    strokeDasharray={e.active ? "0" : "6 5"}
                    style={{ transition: "stroke .5s, stroke-width .5s, stroke-dasharray .5s" }}
                  />
                );
              })}
              {targets.map((n) => (
                <NodeRect key={n.asset_id} n={n} pos={pos[n.asset_id]} isTarget dim={false} flash={flashAsset === n.asset_id} onClick={() => onOpen(n.asset_id)} />
              ))}
              {supplies.map((n) => {
                const connectedSomewhere = edges.some((e) => e.supply_asset_id === n.asset_id && e.active);
                return (
                  <NodeRect key={n.asset_id} n={n} pos={pos[n.asset_id]} isTarget={false} dim={!connectedSomewhere} flash={flashAsset === n.asset_id} onClick={() => onOpen(n.asset_id)} />
                );
              })}
            </svg>
          )}

          <div className="mt-2 flex flex-wrap items-center gap-4 text-[11px] text-slate-500">
            <span className="flex items-center gap-1">
              <svg width="22" height="6"><line x1="0" y1="3" x2="22" y2="3" stroke="#475569" strokeWidth="2.75" /></svg>
              active
            </span>
            <span className="flex items-center gap-1">
              <svg width="22" height="6"><line x1="0" y1="3" x2="22" y2="3" stroke="#cbd5e1" strokeWidth="1.5" strokeDasharray="6 5" /></svg>
              standby backup
            </span>
            <span>● green normal · amber nearing capacity · red critical/degraded · ◻ pulsing = AI analyzing</span>
          </div>
        </section>

        <section className="rounded-xl border border-slate-200 bg-white p-4">
          <h3 className="mb-2 text-sm font-semibold text-slate-700">AI Orchestration Feed</h3>
          {commands.length === 0 && <p className="text-sm text-slate-400">No AI actions yet. Drive telemetry to see decisions.</p>}
          <ul className="max-h-[420px] space-y-2 overflow-y-auto">
            {commands.map((c, i) => (
              <li
                key={c.command_id}
                className={`rounded-md border p-2 cursor-pointer hover:bg-indigo-50/60 transition-colors ${i === 0 ? "border-indigo-300 bg-indigo-50" : "border-slate-100"}`}
                onClick={() => setSelectedCmd(c)}
              >
                <div className="flex items-center justify-between">
                  <span className="font-mono text-xs text-slate-800">{actionText(c)}</span>
                  <span className={`rounded px-1.5 py-0.5 text-[10px] font-medium ${BADGE[c.status] ?? "bg-slate-100 text-slate-700"}`}>
                    {c.status}
                  </span>
                </div>
                <div className="mt-0.5 text-[10px] text-slate-400">
                  {c.asset_id} · {new Date(c.created_at).toLocaleTimeString()}
                </div>
              </li>
            ))}
          </ul>
        </section>
      </div>

      {mapping && (
        <TopologyMapper
          nodes={nodes}
          onClose={() => setMapping(false)}
          onSaved={() => {
            setMapping(false);
            refresh();
          }}
        />
      )}

      {selectedCmd && <CommandDetailDialog command={selectedCmd} onClose={() => setSelectedCmd(null)} onChanged={refresh} />}
    </div>
  );
}
