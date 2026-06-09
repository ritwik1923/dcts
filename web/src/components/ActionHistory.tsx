import { useState } from "react";
import { api } from "../api/client";
import { usePoll } from "../hooks/usePoll";
import type { Command } from "../types";

const STATUS_BADGE: Record<string, string> = {
  Approved: "bg-emerald-100 text-emerald-700",
  Pending: "bg-amber-100 text-amber-700",
  Rejected: "bg-red-100 text-red-700",
};

function actionLabel(c: Command): string {
  const a = c.proposed_action;
  if (a.action_type === "send_alert") return `send_alert(${a.severity ?? "info"})`;
  if (a.action_type === "schedule_maintenance")
    return `schedule_maintenance(${a.resource_id ?? ""})`;
  if (a.action_type === "connect_resource" || a.action_type === "disconnect_resource")
    return `${a.action_type}(${a.resource_id ?? "?"})`;
  return `${a.action_type}(${a.target_value ?? "—"})`;
}

function Row({ c, onChanged }: { c: Command; onChanged: () => void }) {
  const [busy, setBusy] = useState(false);
  const badge = STATUS_BADGE[c.status] ?? "bg-slate-100 text-slate-700";
  const time = new Date(c.created_at).toLocaleTimeString();

  async function act(kind: "approve" | "reject") {
    setBusy(true);
    try {
      if (kind === "approve") await api.approve(c.command_id, "Approved from dashboard");
      else await api.reject(c.command_id, "Rejected from dashboard");
      onChanged();
    } catch (e) {
      alert(`Failed: ${e instanceof Error ? e.message : e}`);
    } finally {
      setBusy(false);
    }
  }

  return (
    <li className="border-b border-slate-100 py-2 last:border-0">
      <div className="flex items-center justify-between">
        <span className="font-mono text-sm text-slate-800">{actionLabel(c)}</span>
        <span className="flex items-center gap-2">
          <span className="text-xs text-slate-400">{time}</span>
          <span className={`rounded px-2 py-0.5 text-xs font-medium ${badge}`}>{c.status}</span>
        </span>
      </div>
      {c.proposed_action.rationale && (
        <p className="mt-0.5 text-xs text-slate-500">“{c.proposed_action.rationale}”</p>
      )}
      {c.status === "Pending" && (
        <div className="mt-1.5 flex gap-2">
          <button
            disabled={busy}
            onClick={() => act("approve")}
            className="rounded bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
          >
            Approve
          </button>
          <button
            disabled={busy}
            onClick={() => act("reject")}
            className="rounded bg-red-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-red-500 disabled:opacity-50"
          >
            Reject
          </button>
        </div>
      )}
    </li>
  );
}

export default function ActionHistory({ assetId }: { assetId: string }) {
  const { data, error, refresh } = usePoll<Command[]>(
    () => api.listCommands(assetId, 10),
    5000,
    [assetId]
  );
  return (
    <section className="rounded-xl border border-slate-200 bg-white p-4">
      <h3 className="mb-2 text-sm font-semibold text-slate-700">Recent Actions (LLM)</h3>
      {error && <p className="text-sm text-red-600">{error}</p>}
      {data && data.length === 0 && (
        <p className="text-sm text-slate-400">No actions yet for this asset.</p>
      )}
      <ul>
        {(data ?? []).map((c) => (
          <Row key={c.command_id} c={c} onChanged={refresh} />
        ))}
      </ul>
    </section>
  );
}
