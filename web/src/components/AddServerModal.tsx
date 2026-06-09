import { useState } from "react";
import { api } from "../api/client";
import { limitsForType } from "../lib/status";

interface Props {
  onClose: () => void;
  onCreated: (id: string) => void;
}

const TYPES = ["server", "hvac-cooler", "pdu", "water-pump"];

export default function AddServerModal({ onClose, onCreated }: Props) {
  const [id, setId] = useState("");
  const [type, setType] = useState("server");
  const [location, setLocation] = useState("");
  const [model, setModel] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const lim = limitsForType(type);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await api.createAsset({
        asset_id: id.trim(),
        type,
        location: location.trim(),
        metadata: model ? { model } : {},
      });
      onCreated(id.trim());
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  const field = "mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm";

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4">
      <form
        onSubmit={submit}
        className="w-full max-w-md rounded-xl bg-white p-6 shadow-xl"
      >
        <div className="mb-4 flex items-center justify-between">
          <h2 className="text-lg font-semibold">Register New Server</h2>
          <button type="button" onClick={onClose} className="text-slate-400 hover:text-slate-600">
            ✕
          </button>
        </div>

        <label className="block text-sm font-medium text-slate-700">
          Asset ID *
          <input
            className={field}
            value={id}
            onChange={(e) => setId(e.target.value)}
            placeholder="dc2-server-02"
            pattern="[a-z0-9\-]+"
            title="lowercase letters, numbers and dashes"
            required
          />
        </label>

        <label className="mt-3 block text-sm font-medium text-slate-700">
          Server Type *
          <select className={field} value={type} onChange={(e) => setType(e.target.value)}>
            {TYPES.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
        </label>

        <label className="mt-3 block text-sm font-medium text-slate-700">
          Location *
          <input
            className={field}
            value={location}
            onChange={(e) => setLocation(e.target.value)}
            placeholder="DataCenter-US-East-1/Rack-R7/Unit-A02"
            required
          />
        </label>

        <label className="mt-3 block text-sm font-medium text-slate-700">
          Model / Specs (optional)
          <input
            className={field}
            value={model}
            onChange={(e) => setModel(e.target.value)}
            placeholder="Dell PowerEdge R750"
          />
        </label>

        <p className="mt-3 rounded-md bg-slate-50 p-2 text-xs text-slate-500">
          Safe limits for <b>{type}</b>: temp ≤ {lim.temp}°C, power ≤ {lim.power}kW,
          airflow ≤ {lim.airflow} m³/h. (Set per asset type by the physics model.)
        </p>

        {error && <p className="mt-3 text-sm text-red-600">{error}</p>}

        <div className="mt-5 flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="rounded-md px-4 py-2 text-sm font-medium text-slate-600 hover:bg-slate-100"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={busy}
            className="rounded-md bg-emerald-600 px-4 py-2 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
          >
            {busy ? "Saving…" : "Save Server"}
          </button>
        </div>
      </form>
    </div>
  );
}
