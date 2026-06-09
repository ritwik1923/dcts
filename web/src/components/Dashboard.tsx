import { api } from "../api/client";
import { usePoll } from "../hooks/usePoll";
import type { TwinSummary } from "../types";
import ServerCard from "./ServerCard";

interface Props {
  onOpen: (id: string) => void;
  refreshKey: number;
}

export default function Dashboard({ onOpen, refreshKey }: Props) {
  const { data, error, loading } = usePoll<TwinSummary[]>(
    api.listTwins,
    5000,
    [refreshKey]
  );

  if (loading && !data) {
    return <p className="p-8 text-slate-500">Loading servers…</p>;
  }
  if (error) {
    return <p className="p-8 text-red-600">Failed to load: {error}</p>;
  }
  const twins = data ?? [];
  if (twins.length === 0) {
    return (
      <p className="p-8 text-slate-500">
        No servers registered yet. Click <b>+ Add Server</b> to begin.
      </p>
    );
  }

  return (
    <div className="grid grid-cols-1 gap-4 p-6 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
      {twins.map((t) => (
        <ServerCard key={t.asset_id} twin={t} onOpen={onOpen} />
      ))}
    </div>
  );
}
