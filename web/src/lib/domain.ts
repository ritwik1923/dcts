import type { CurrentMetrics } from "../types";
import { fmt } from "./status";

export type Level = "high" | "mid" | "low";

export interface StatDef {
  label: string;
  key: keyof CurrentMetrics;
  unit: string;
}
export interface ChartDef {
  label: string;
  key: keyof CurrentMetrics;
  kind: "line" | "area";
  color: string;
}

export interface IMetricPresenter {
  getPanelStats(): StatDef[];
  getPanelCharts(): [ChartDef, ChartDef];
  getGraphLabel(m: CurrentMetrics): string;
}

export interface ITopologyNode {
  supportsTopologyView(): boolean;
}

export interface ITelemetrySimulator {
  getSimulationRanges(level: Level): [string, number, string][];
  getDegradationReadings(): [string, number, string][];
}

export interface IAssetFactory {
  createPresenter(): IMetricPresenter;
  createSimulator(): ITelemetrySimulator;
  createTopology(): ITopologyNode;
}

function pick(range: [number, number]): number {
  return range[0] + Math.random() * (range[1] - range[0]);
}

type Band = Record<string, [number, number]>;

class ServerFactory implements IAssetFactory {
  createPresenter(): IMetricPresenter {
    return {
      getPanelStats: () => [
        { label: "Temperature", key: "temperature_c", unit: "°C" },
        { label: "Power", key: "power_kw", unit: "kW" },
        { label: "Airflow", key: "airflow_m3_h", unit: "m³/h" },
        { label: "Humidity", key: "humidity_pct", unit: "%" },
        { label: "Vibration", key: "vibration_hz", unit: "Hz" },
      ],
      getPanelCharts: () => [
        { label: "Temperature (°C)", key: "temperature_c", kind: "line", color: "#ef4444" },
        { label: "Power (kW)", key: "power_kw", kind: "area", color: "#6366f1" },
      ],
      getGraphLabel: (m) => `${fmt(m.temperature_c)}°C · ${fmt(m.power_kw)}kW`,
    };
  }
  createSimulator(): ITelemetrySimulator {
    return {
      getSimulationRanges: (level) => {
        const bands: Record<Level, Band> = {
          high: { temperature: [75, 82], power: [4.5, 4.9], airflow: [8000, 8500], humidity: [40, 45], vibration: [50, 60], workload: [85, 95] },
          mid: { temperature: [55, 65], power: [2.5, 3.5], airflow: [5000, 6000], humidity: [45, 50], vibration: [30, 40], workload: [45, 55] },
          low: { temperature: [35, 45], power: [1.0, 1.5], airflow: [3000, 4000], humidity: [50, 55], vibration: [15, 25], workload: [10, 20] },
        };
        const r = bands[level];
        return [
          ["temperature", pick(r.temperature), "celsius"],
          ["power", pick(r.power), "kw"],
          ["airflow", pick(r.airflow), "m3/h"],
          ["humidity", pick(r.humidity), "percent"],
          ["vibration", pick(r.vibration), "hz"],
          ["workload", pick(r.workload), "percent"],
        ];
      },
      getDegradationReadings: () => [
        ["temperature", 92, "celsius"],
        ["power", 5.2, "kw"],
        ["workload", 100, "percent"],
      ],
    };
  }
  createTopology(): ITopologyNode {
    return { supportsTopologyView: () => true };
  }
}

class WaterPumpFactory implements IAssetFactory {
  createPresenter(): IMetricPresenter {
    return {
      getPanelStats: () => [
        { label: "Intake", key: "water_intake_l_min", unit: "L/min" },
        { label: "Outlet flow", key: "water_outlet_l_min", unit: "L/min" },
        { label: "Capacity", key: "water_capacity_l_min", unit: "L/min" },
        { label: "Outlet temp", key: "outlet_temp_c", unit: "°C" },
      ],
      getPanelCharts: () => [
        { label: "Outlet flow (L/min)", key: "water_outlet_l_min", kind: "line", color: "#0ea5e9" },
        { label: "Outlet temp (°C)", key: "outlet_temp_c", kind: "area", color: "#ef4444" },
      ],
      getGraphLabel: (m) => `out ${fmt(m.water_outlet_l_min, 0)}/${fmt(m.water_capacity_l_min, 0)} L/min`,
    };
  }
  createSimulator(): ITelemetrySimulator {
    return {
      getSimulationRanges: (level) => {
        const bands: Record<Level, Band> = {
          high: { water_intake: [50, 58], water_outlet: [48, 53], water_capacity: [60, 60], outlet_temp: [44, 50] },
          mid: { water_intake: [34, 42], water_outlet: [33, 40], water_capacity: [60, 60], outlet_temp: [38, 44] },
          low: { water_intake: [18, 26], water_outlet: [17, 25], water_capacity: [60, 60], outlet_temp: [30, 36] },
        };
        const r = bands[level];
        return [
          ["water_intake", pick(r.water_intake), "l/min"],
          ["water_outlet", pick(r.water_outlet), "l/min"],
          ["water_capacity", pick(r.water_capacity), "l/min"],
          ["outlet_temp", pick(r.outlet_temp), "celsius"],
        ];
      },
      getDegradationReadings: () => [
        ["water_intake", 52, "l/min"],
        ["water_outlet", 18, "l/min"],
        ["water_capacity", 60, "l/min"],
        ["outlet_temp", 46, "celsius"],
      ],
    };
  }
  createTopology(): ITopologyNode {
    return { supportsTopologyView: () => false };
  }
}

class PDUFactory implements IAssetFactory {
  createPresenter(): IMetricPresenter {
    return {
      getPanelStats: () => [
        { label: "Intake", key: "power_intake_w", unit: "W" },
        { label: "Outtake", key: "power_outtake_w", unit: "W" },
        { label: "Current", key: "current_wattage_w", unit: "W" },
        { label: "Capacity", key: "power_capacity_w", unit: "W" },
      ],
      getPanelCharts: () => [
        { label: "Current draw (W)", key: "current_wattage_w", kind: "line", color: "#f59e0b" },
        { label: "Outtake (W)", key: "power_outtake_w", kind: "area", color: "#6366f1" },
      ],
      getGraphLabel: (m) => `${fmt(m.current_wattage_w, 0)}/${fmt(m.power_capacity_w, 0)} W`,
    };
  }
  createSimulator(): ITelemetrySimulator {
    return {
      getSimulationRanges: (level) => {
        const bands: Record<Level, Band> = {
          high: { power_intake: [4300, 4600], power_outtake: [4100, 4400], current_wattage: [4100, 4450], power_capacity: [5000, 5000] },
          mid: { power_intake: [2900, 3400], power_outtake: [2800, 3300], current_wattage: [2800, 3300], power_capacity: [5000, 5000] },
          low: { power_intake: [1400, 1900], power_outtake: [1300, 1800], current_wattage: [1400, 1800], power_capacity: [5000, 5000] },
        };
        const r = bands[level];
        return [
          ["power_intake", pick(r.power_intake), "w"],
          ["power_outtake", pick(r.power_outtake), "w"],
          ["current_wattage", pick(r.current_wattage), "w"],
          ["power_capacity", pick(r.power_capacity), "w"],
        ];
      },
      getDegradationReadings: () => [
        ["power_intake", 4500, "w"],
        ["power_outtake", 1500, "w"],
        ["current_wattage", 4400, "w"],
        ["power_capacity", 5000, "w"],
      ],
    };
  }
  createTopology(): ITopologyNode {
    return { supportsTopologyView: () => false };
  }
}

class Registry {
  private factories: Record<string, IAssetFactory> = {};
  
  register(type: string, factory: IAssetFactory) {
    this.factories[type] = factory;
  }
  
  getFactory(type: string): IAssetFactory {
    return this.factories[type] || this.factories["server"];
  }
}

export const AssetRegistry = new Registry();
AssetRegistry.register("server", new ServerFactory());
AssetRegistry.register("hvac-cooler", new ServerFactory());
AssetRegistry.register("water-pump", new WaterPumpFactory());
AssetRegistry.register("pdu", new PDUFactory());
