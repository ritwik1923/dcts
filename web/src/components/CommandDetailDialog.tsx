import { useState } from "react";
import { api } from "../api/client";
import type { Command } from "../types";

interface Props {
  command: Command;
  onClose: () => void;
  onChanged?: () => void;
}

const BADGE: Record<string, string> = {
  Approved: "bg-emerald-100 text-emerald-700",
  Pending: "bg-amber-100 text-amber-700",
  Rejected: "bg-red-100 text-red-700",
};

function Row({ label, value }: { label: string; value: React.ReactNode }) {
  if (value == null || value === "") return null;
  return (
    <div className="flex gap-3 border-b border-slate-100 py-2 last:border-0">
      <span className="w-40 shrink-0 text-xs font-medium text-slate-500">{label}</span>
      <span className="text-sm text-slate-800 break-all">{value}</span>
    </div>
  );
}

export default function CommandDetailDialog({ command: c, onClose, onChanged }: Props) {
  const a = c.proposed_action;
  const v = c.physics_verdict;
  const badge = BADGE[c.status] ?? "bg-slate-100 text-slate-700";
  const [busy, setBusy] = useState(false);

  async function act(kind: "approve" | "reject") {
    setBusy(true);
    try {
      if (kind === "approve") await api.approve(c.command_id, "Approved from detail dialog");
      else await api.reject(c.command_id, "Rejected from detail dialog");
      onChanged?.();
      onClose();
    } catch (e) {
      alert(`Failed: ${e instanceof Error ? e.message : e}`);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4"
      onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}
    >
      <div className="w-full max-w-2xl rounded-xl bg-white shadow-xl">
        {/* Header */}
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-4">
          <div className="flex items-center gap-2">
            <span className="flex h-6 w-6 items-center justify-center rounded-full bg-indigo-600 text-xs font-bold text-white">
              AI
            </span>
            <h2 className="text-base font-semibold text-slate-800">AI Suggestion Detail</h2>
          </div>
          <button onClick={onClose} className="text-slate-400 hover:text-slate-600 text-lg">✕</button>
        </div>

        {/* Body */}
        <div className="max-h-[70vh] overflow-y-auto px-5 py-4 space-y-1">
          <Row label="Action" value={a.action_type} />
          <Row label="Status" value={
            <span className={`rounded px-2 py-0.5 text-xs font-medium ${badge}`}>{c.status}</span>
          } />
          <Row label="Asset ID" value={c.asset_id} />
          <Row label="Resource ID" value={a.resource_id} />
          <Row label="Connection Type" value={a.connection_type} />
          <Row label="Target Value" value={a.target_value != null ? String(a.target_value) : null} />
          <Row label="Severity" value={a.severity} />
          <Row label="Created" value={new Date(c.created_at).toLocaleString()} />
          <Row label="Dispatched" value={c.dispatched_at ? new Date(c.dispatched_at).toLocaleString() : null} />
          <Row label="LLM Turns" value={c.llm_turns != null ? String(c.llm_turns) : null} />
          <Row label="Cycle Duration" value={c.cycle_duration_seconds != null ? `${c.cycle_duration_seconds.toFixed(1)}s` : null} />
          <Row label="Command ID" value={<span className="font-mono text-xs">{c.command_id}</span>} />
          <Row label="Analysis ID" value={<span className="font-mono text-xs">{c.analysis_id}</span>} />

          {a.rationale && (
            <div className="mt-3 rounded-lg bg-indigo-50 p-3">
              <p className="text-xs font-medium text-indigo-700 mb-1">Rationale</p>
              <p className="text-sm leading-relaxed text-slate-700 whitespace-pre-wrap">{a.rationale}</p>
            </div>
          )}

          {v && (
            <div className={`mt-3 rounded-lg p-3 ${v.pass ? "bg-emerald-50" : "bg-red-50"}`}>
              <p className={`text-xs font-medium ${v.pass ? "text-emerald-700" : "text-red-700"} mb-1`}>
                Physics Verdict: {v.pass ? "Passed" : "Failed"}
                {v.confidence != null && ` · ${Math.round(v.confidence * 100)}% confidence`}
              </p>
              {v.reason && <p className="text-sm text-slate-600">{v.reason}</p>}
            </div>
          )}

          {c.operator_notes && (
            <div className="mt-3 rounded-lg bg-slate-50 p-3">
              <p className="text-xs font-medium text-slate-500 mb-1">Operator Notes</p>
              <p className="text-sm text-slate-700">{c.operator_notes}</p>
            </div>
          )}

          {c.rejection_reason && (
            <div className="mt-3 rounded-lg bg-red-50 p-3">
              <p className="text-xs font-medium text-red-600 mb-1">Rejection Reason</p>
              <p className="text-sm text-slate-700">{c.rejection_reason}</p>
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="border-t border-slate-200 px-5 py-3 flex items-center justify-between">
          {c.status === "Pending" ? (
            <div className="flex gap-2">
              <button
                disabled={busy}
                onClick={() => act("approve")}
                className="rounded-md bg-emerald-600 px-4 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
              >
                {busy ? "…" : "✓ Approve"}
              </button>
              <button
                disabled={busy}
                onClick={() => act("reject")}
                className="rounded-md bg-red-600 px-4 py-2 text-sm font-medium text-white hover:bg-red-500 disabled:opacity-50"
              >
                {busy ? "…" : "✕ Reject"}
              </button>
            </div>
          ) : <div />}
          <button
            onClick={onClose}
            className="rounded-md px-4 py-2 text-sm font-medium text-slate-600 hover:bg-slate-100"
          >
            Close
          </button>
        </div>
      </div>
    </div>
  );
}
