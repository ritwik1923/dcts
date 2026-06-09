import { useState } from "react";
import Header from "./components/Header";
import Dashboard from "./components/Dashboard";
import DataCenterGraph from "./components/DataCenterGraph";
import ServerDetail from "./components/ServerDetail";
import AddServerModal from "./components/AddServerModal";

type View = "servers" | "graph";

export default function App() {
  const [selected, setSelected] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [refreshKey, setRefreshKey] = useState(0);
  const [view, setView] = useState<View>("servers");

  const refresh = () => setRefreshKey((k) => k + 1);

  const tab = (v: View, label: string) => (
    <button
      onClick={() => setView(v)}
      className={`rounded-md px-3 py-1.5 text-sm font-medium ${
        view === v ? "bg-white text-indigo-700 shadow-sm" : "text-slate-500 hover:text-slate-700"
      }`}
    >
      {label}
    </button>
  );

  return (
    <div className="min-h-full">
      <Header onAdd={() => setAdding(true)} onRefresh={refresh} />

      <main className="mx-auto max-w-7xl">
        <div className="flex gap-1 px-6 pt-4">
          <div className="inline-flex rounded-lg bg-slate-200 p-1">
            {tab("servers", "Servers")}
            {tab("graph", "Orchestration")}
          </div>
        </div>
        {view === "servers" ? (
          <Dashboard onOpen={setSelected} refreshKey={refreshKey} />
        ) : (
          <DataCenterGraph onOpen={setSelected} />
        )}
      </main>

      {selected && (
        <ServerDetail
          assetId={selected}
          onClose={() => setSelected(null)}
          onDeleted={() => {
            setSelected(null);
            refresh();
          }}
        />
      )}

      {adding && (
        <AddServerModal
          onClose={() => setAdding(false)}
          onCreated={(id) => {
            setAdding(false);
            refresh();
            setSelected(id);
          }}
        />
      )}
    </div>
  );
}
