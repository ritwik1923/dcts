import { useState } from "react";
import { api } from "../api/client";
import { usePoll } from "../hooks/usePoll";
import type { Command } from "../types";
import CommandDetailDialog from "./CommandDetailDialog";

// Human label for the AI's proposed action (mirrors ActionHistory's mapping so the
// suggestion reads the same way it does in the history list).
function actionLabel(c: Command): string {
  const a = c.proposed_action;
  if (a.action_type === "send_alert") return `Send alert (${a.severity ?? "info"})`;
  if (a.action_type === "schedule_maintenance")
    return `Schedule maintenance${a.resource_id ? ` · ${a.resource_id}` : ""}`;
  if (a.action_type === "connect_resource")
    return `Connect ${a.resource_id ?? "resource"}`;
  if (a.action_type === "disconnect_resource")
    return `Disconnect ${a.resource_id ?? "resource"}`;
  if (a.target_value != null) return `${a.action_type} → ${a.target_value}`;
  return a.action_type;
}

const STATUS_BADGE: Record<string, string> = {
  Approved: "bg-emerald-100 text-emerald-700",
  Pending: "bg-amber-100 text-amber-700",
  Rejected: "bg-red-100 text-red-700",
};

function Verdict({ c }: { c: Command }) {
  const v = c.physics_verdict;
  if (!v) return null;
  const tone = v.pass ? "text-emerald-600" : "text-red-600";
  return (
    <div className="mt-3 rounded-lg bg-slate-50 p-2.5 text-xs">
      <span className={`font-medium ${tone}`}>
        Physics check: {v.pass ? "passed" : "failed"}
        {v.confidence != null && ` · ${Math.round(v.confidence * 100)}% conf.`}
      </span>
      {v.reason && <p className="mt-0.5 text-slate-500">{v.reason}</p>}
    </div>
  );
}

function Suggestion({ c, onChanged, onSelect }: { c: Command; onChanged: () => void; onSelect: () => void }) {
  const [busy, setBusy] = useState(false);
  const badge = STATUS_BADGE[c.status] ?? "bg-slate-100 text-slate-700";

  async function act(kind: "approve" | "reject") {
    setBusy(true);
    try {
      if (kind === "approve") await api.approve(c.command_id, "Approved from AI suggestion");
      else await api.reject(c.command_id, "Rejected from AI suggestion");
      onChanged();
    } catch (e) {
      alert(`Failed: ${e instanceof Error ? e.message : e}`);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="rounded-xl border border-indigo-200 bg-indigo-50/40 p-3 cursor-pointer hover:bg-indigo-50/70 transition-colors" onClick={onSelect}>
      <div className="flex items-start justify-between gap-2">
        <span className="text-sm font-semibold text-slate-900">{actionLabel(c)}</span>
        <span className={`shrink-0 rounded px-2 py-0.5 text-xs font-medium ${badge}`}>
          {c.status}
        </span>
      </div>

      {c.proposed_action.rationale && (
        <p className="mt-1.5 text-xs leading-relaxed text-slate-600">
          “{c.proposed_action.rationale}”
        </p>
      )}

      <Verdict c={c} />

      <div className="mt-2 flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-slate-400">
        <span>{new Date(c.created_at).toLocaleTimeString()}</span>
        {c.llm_turns != null && <span>{c.llm_turns} LLM turns</span>}
        {c.cycle_duration_seconds != null && (
          <span>{c.cycle_duration_seconds.toFixed(1)}s cycle</span>
        )}
      </div>

      {c.status === "Pending" && (
        <div className="mt-3 flex gap-2">
          <button
            disabled={busy}
            onClick={(e) => { e.stopPropagation(); act("approve"); }}
            className="flex-1 rounded-md bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
          >
            Approve
          </button>
          <button
            disabled={busy}
            onClick={(e) => { e.stopPropagation(); act("reject"); }}
            className="flex-1 rounded-md bg-red-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-red-500 disabled:opacity-50"
          >
            Reject
          </button>
        </div>
      )}
    </div>
  );
}

export default function AISuggestionPanel({ assetId }: { assetId: string }) {
  const { data, error, refresh } = usePoll<Command[]>(
    () => api.listCommands(assetId, 5),
    5000,
    [assetId]
  );

  const commands = data ?? [];
  const [latest, ...rest] = commands;
  const [selected, setSelected] = useState<Command | null>(null);

  return (
    <section className="rounded-xl border border-slate-200 bg-white p-4">
      <div className="mb-3 flex items-center gap-2">
        <span className="flex h-6 w-6 items-center justify-center rounded-full bg-indigo-600 text-xs font-bold text-white">
          AI
        </span>
        <h3 className="text-sm font-semibold text-slate-700">AI Suggestion</h3>
      </div>

      {error && <p className="text-sm text-red-600">{error}</p>}

      {data && commands.length === 0 && (
        <p className="text-sm text-slate-400">
          No suggestions yet. The optimizer proposes an action once the analysis window
          fills — stream telemetry or degrade this asset to trigger one.
        </p>
      )}

      {latest && <Suggestion c={latest} onChanged={refresh} onSelect={() => setSelected(latest)} />}

      {rest.length > 0 && (
        <div className="mt-4">
          <p className="mb-1.5 text-xs font-medium uppercase tracking-wide text-slate-400">
            Earlier
          </p>
          <div className="space-y-2">
            {rest.map((c) => (
              <Suggestion key={c.command_id} c={c} onChanged={refresh} onSelect={() => setSelected(c)} />
            ))}
          </div>
        </div>
      )}

      {selected && <CommandDetailDialog command={selected} onClose={() => setSelected(null)} onChanged={refresh} />}
    </section>
  );
}
