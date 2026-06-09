import { useEffect, useState } from "react";
import { api, type EdgeInput } from "../api/client";
import type { ConnectionType, DCNode } from "../types";

// TopologyMapper lets an operator wire a target server to existing supply nodes: each
// pump/PDU can be Primary (active), Backup (standby), or unconnected. It preloads the
// target's current wiring, so setting a node to "Not connected" and saving UNPLUGS it.
// A quick-setup button seeds the canonical WP1/WP2 · PDU1/PDU2 demo.

type Role = "none" | "primary" | "backup";

function connForType(type: string): ConnectionType {
  return type === "pdu" ? "power" : "coolant";
}

interface Props {
  nodes: DCNode[];
  onClose: () => void;
  onSaved: () => void;
}

export default function TopologyMapper({ nodes, onClose, onSaved }: Props) {
  const servers = nodes.filter((n) => n.type === "server");
  const pumps = nodes.filter((n) => n.type === "water-pump");
  const pdus = nodes.filter((n) => n.type === "pdu");

  const [target, setTarget] = useState(servers[0]?.asset_id ?? "");
  const [roles, setRoles] = useState<Record<string, Role>>({});
  // Supply nodes currently wired to `target` — used to know what to unplug on save.
  const [connectedIds, setConnectedIds] = useState<Set<string>>(new Set());
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const setRole = (id: string, r: Role) => setRoles((prev) => ({ ...prev, [id]: r }));

  // Preload the selected server's current wiring so the modal reflects reality: connected
  // pumps/PDUs show as Primary/Backup, the rest as "Not connected". Turning one off and
  // saving then unplugs it.
  useEffect(() => {
    if (!target) {
      setRoles({});
      setConnectedIds(new Set());
      return;
    }
    let cancelled = false;
    setLoading(true);
    setError(undefined);
    api
      .getTopology(target)
      .then((topo) => {
        if (cancelled) return;
        const next: Record<string, Role> = {};
        const ids = new Set<string>();
        for (const n of topo.connected ?? []) {
          next[n.asset_id] = n.active ? "primary" : "backup";
          ids.add(n.asset_id);
        }
        setRoles(next);
        setConnectedIds(ids);
      })
      .catch((e) => {
        if (!cancelled) setError(e instanceof Error ? e.message : "Could not load current topology.");
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [target]);

  async function save() {
    if (!target) {
      setError("Pick a target server first.");
      return;
    }
    setBusy(true);
    setError(undefined);
    try {
      const edges: EdgeInput[] = Object.entries(roles)
        .filter(([, r]) => r !== "none")
        .map(([id, r]) => {
          const node = nodes.find((n) => n.asset_id === id)!;
          return { supply_asset_id: id, connection_type: connForType(node.type), active: r === "primary" };
        });
      // Unplug: anything that was connected but is now "Not connected".
      const toUnplug = [...connectedIds].filter((id) => (roles[id] ?? "none") === "none");
      if (edges.length === 0 && toUnplug.length === 0) {
        setError("No changes to save. Set a pump/PDU to Primary, Backup, or Not connected.");
        setBusy(false);
        return;
      }
      await Promise.all(toUnplug.map((id) => api.unmap(target, id)));
      if (edges.length > 0) await api.setTopology(target, edges);
      onSaved();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function quickDemo() {
    setBusy(true);
    setError(undefined);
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
          /* already exists */
        }
      }
      const tgt = target || servers[0]?.asset_id;
      if (!tgt) throw new Error("Register a server first.");
      await api.setTopology(tgt, [
        { supply_asset_id: "wp1", connection_type: "coolant", active: true },
        { supply_asset_id: "pdu1", connection_type: "power", active: true },
        { supply_asset_id: "wp2", connection_type: "coolant", active: false },
        { supply_asset_id: "pdu2", connection_type: "power", active: false },
      ]);
      onSaved();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  const field = "mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm";
  const roleSelect = (id: string) => (
    <select
      className="rounded-md border border-slate-300 px-2 py-1 text-xs"
      value={roles[id] ?? "none"}
      onChange={(e) => setRole(id, e.target.value as Role)}
    >
      <option value="none">Not connected</option>
      <option value="primary">Primary (active)</option>
      <option value="backup">Backup (standby)</option>
    </select>
  );

  function SupplyList({ title, items, empty }: { title: string; items: DCNode[]; empty: string }) {
    return (
      <div>
        <div className="mb-1 text-sm font-medium text-slate-700">{title}</div>
        {items.length === 0 ? (
          <p className="text-xs text-slate-400">{empty}</p>
        ) : (
          <ul className="space-y-1.5">
            {items.map((n) => (
              <li key={n.asset_id} className="flex items-center justify-between rounded-md bg-slate-50 px-2 py-1.5">
                <span className="text-sm text-slate-700">{n.asset_id}</span>
                {roleSelect(n.asset_id)}
              </li>
            ))}
          </ul>
        )}
      </div>
    );
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4">
      <div className="w-full max-w-lg rounded-xl bg-white p-6 shadow-xl">
        <div className="mb-4 flex items-center justify-between">
          <h2 className="text-lg font-semibold">Configure Resource Topology</h2>
          <button onClick={onClose} className="text-slate-400 hover:text-slate-600">✕</button>
        </div>

        <label className="block text-sm font-medium text-slate-700">
          Target server
          <select className={field} value={target} onChange={(e) => setTarget(e.target.value)}>
            {servers.length === 0 && <option value="">No servers registered</option>}
            {servers.map((s) => (
              <option key={s.asset_id} value={s.asset_id}>{s.asset_id}</option>
            ))}
          </select>
        </label>

        <div className="mt-4 grid grid-cols-2 gap-4">
          <SupplyList title="Water pumps (coolant)" items={pumps} empty="No water-pump assets registered." />
          <SupplyList title="PDUs (power)" items={pdus} empty="No PDU assets registered." />
        </div>

        {error && <p className="mt-3 text-sm text-red-600">{error}</p>}

        <div className="mt-5 flex items-center justify-between">
          <button
            onClick={quickDemo}
            disabled={busy}
            className="rounded-md border border-indigo-300 px-3 py-2 text-sm font-medium text-indigo-700 hover:bg-indigo-50 disabled:opacity-50"
          >
            Quick demo setup (WP1/WP2 · PDU1/PDU2)
          </button>
          <div className="flex gap-2">
            <button onClick={onClose} className="rounded-md px-4 py-2 text-sm font-medium text-slate-600 hover:bg-slate-100">
              Cancel
            </button>
            <button
              onClick={save}
              disabled={busy || loading}
              className="rounded-md bg-emerald-600 px-4 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
            >
              {busy ? "Saving…" : loading ? "Loading…" : "Save mapping"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
