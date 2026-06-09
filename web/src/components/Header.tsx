interface Props {
  onAdd: () => void;
  onRefresh: () => void;
}

export default function Header({ onAdd, onRefresh }: Props) {
  return (
    <header className="bg-slate-900 text-white">
      <div className="mx-auto flex max-w-7xl items-center justify-between px-6 py-4">
        <h1 className="flex items-center gap-2 text-lg font-semibold">
          <span>🖥️</span> DCTS Server Monitor
        </h1>
        <div className="flex gap-2">
          <button
            onClick={onRefresh}
            className="rounded-md bg-slate-700 px-3 py-1.5 text-sm font-medium hover:bg-slate-600"
          >
            Refresh
          </button>
          <button
            onClick={onAdd}
            className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium hover:bg-emerald-500"
          >
            + Add Server
          </button>
        </div>
      </div>
    </header>
  );
}
