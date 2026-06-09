
---

# **Unified DCTS Plan: Frontend, Graph Architecture, & AI-Driven Automation**

## **1. System Context & Architecture Overview**

The DCTS is a comprehensive server monitoring and automation platform. It features a Go-based REST API backend that ingests telemetry, updates digital twin states, and leverages an LLM to autonomously reason and generate control commands.

The user interface is built with **React + TypeScript**, embedded directly within the Go server. It provides operators with a real-time dashboard to monitor 2U servers, visualize telemetry via WebSockets, and track LLM-driven actions (Pending vs. Approved).

### **1.1. Graph-Based Topology**

Instead of treating servers as isolated entities, the system utilizes a **Graph Logic** topology to manage physical resource dependencies.

* **Target Node:** `server1` (Data Center 2U Server).
* **Supply Nodes:** `Water pump 1` (WP1), `Water pump 2` (WP2 - backup), `PDU 1`, `PDU 2 backup`.
* **Edges:** Represent active physical connections (e.g., coolant flow, power delivery).

---

## **2. Frontend Integration & UI Configuration**

The UI must allow operators to define the baseline graph state.

### **UI Dashboard & Graph Configuration**

* **Base Configuration:** Using the UI dashboard, an operator registers `server1` and maps it to its primary resources: `WP1` and `PDU1`.
* **Visualizing the Graph:** The Detail View for `server1` includes a topological map showing active connections (solid lines) and available backup connections (dashed lines) to `WP2` and `PDU2`.
* **Real-Time Status:** Nodes dynamically change color (Green = Normal, Yellow = Nearing Capacity, Red = Critical) based on telemetry.

---

## **3. Telemetry Definitions & Asset Constraints**

To support the graph logic and alternative resource usage, the telemetry schema is expanded to include specific metrics for the cooling and power supply nodes.

### **Server Metrics**

* **Temperature (°C):** Server package temperature.
* **Workload Status:** Current computational demand.

### **Water Pump (WP) Metrics**

* **Capacity:** Maximum capable water flow (**L/min**).
* **Water Intake:** Current water drawn into the pump (**L/min**).
* **Water Outlet:** Current water pushed to the server (**L/min**).
* **Outlet Temperature (°C):** Temperature of the water leaving the pump toward the server.

### **Power Distribution Unit (PDU) Metrics**

* **Capacity:** Maximum rated power delivery (**W**).
* **Power Intake:** Power drawn from the facility grid (**W**).
* **Power Outtake:** Power delivered to the server (**W**).
* **Current Wattage:** Real-time load (**W**).

---

## **4. AI Decision Graph Logic**

The LLM continuously folds telemetry into a digital twin state and evaluates the graph's health every 6 seconds. The AI can dynamically create or remove edges (connections) between the server and its supply nodes.

### **A. High Demand (Resource Addition)**

If `server1` experiences a workload spike, its temperature and power draw will increase.

* **Trigger:** `server1` temperature exceeds safe thresholds, or `PDU1` reaches >90% capacity.
* **AI Action:** The LLM decides that current resources are insufficient. It dispatches a command to **activate backup resources**:
* `connect_resource(target='server1', resource='WP2')`
* `connect_resource(target='server1', resource='PDU2')`


* **Result:** `server1` is now actively served by WP1 + WP2 (increased cooling flow) and PDU1 + PDU2 (load balancing).

### **B. Metric Normalization (Resource Removal)**

When the workload subsides, running excess pumps and PDUs wastes energy and affects the PUE (Power Usage Effectiveness) target.

* **Trigger:** `server1` temperature stabilizes safely below the threshold, and total wattage drops below the capacity of a single PDU.
* **AI Action:** The LLM prunes the graph to save energy.
* `disconnect_resource(target='server1', resource='WP2')`
* `disconnect_resource(target='server1', resource='PDU2')`



### **C. Resource Alternation (Telemetry-Based Failover)**

The AI monitors the health of the supply nodes themselves, not just the server.

* **Trigger:** `WP1` reports a high `outlet_temp_c` (indicating poor heat dissipation) or `PDU1` shows anomalous power intake/outtake ratios.
* **AI Action:** The LLM executes a seamless failover to balance wear and tear or mitigate hardware degradation.
* *Step 1:* `connect_resource(target='server1', resource='WP2')`
* *Step 2:* `disconnect_resource(target='server1', resource='WP1')`


* **Result:** `WP2` becomes the primary cooling source while `WP1` is placed in standby or flagged via a `schedule_maintenance()` command.

---

## **5. Scenario: 24-Hour Graph-Aware Automation**

### **Phase 1: Normal Operation (00:00 - 07:00)**

* **Graph State:** `server1` ← `WP1`, `PDU1`.
* **Metrics:** Temp is **55°C**, WP1 outlet temp is **22°C**, PDU1 load is **1.2 kW**.
* **AI Action:** LLM maintains the baseline configuration.

### **Phase 2: Morning Spike & Resource Addition (08:30)**

* **Graph State:** `server1` ← `WP1`, `PDU1`.
* **Metrics:** Workload spikes. `server1` temp rises rapidly at **+0.5°C/sec**. `PDU1` load hits **4.8 kW** (near its **5.0 kW** capacity). `WP1` is maxed out on water outlet capacity.
* **AI Action:** LLM proposes activating backups to prevent thermal throttling or a tripped breaker.
* `Command: connect_resource(WP2)` → **Approved**
* `Command: connect_resource(PDU2)` → **Approved**


* **Result:** `server1` is stabilized by the combined flow of WP1+WP2 and the distributed power of PDU1+PDU2.

### **Phase 3: Telemetry Degradation (14:45)**

* **Graph State:** `server1` ← `WP1`, `WP2`, `PDU1`, `PDU2`.
* **Metrics:** `WP1` telemetry shows `water_intake` is normal, but `water_outlet` drops by **40%**, indicating a partial blockage or failing impeller.
* **AI Action:** LLM detects the anomaly on the supply node.
* `Command: disconnect_resource(WP1)` → **Approved**
* `Command: schedule_maintenance(WP1)` → **Approved** (Sent to UI as Pending/Alert for human review).


* **Result:** `WP2` takes over 100% of the cooling load. The operator sees a yellow warning badge on the UI dashboard for `WP1`.

### **Phase 4: Evening Reduction (20:00)**

* **Graph State:** `server1` ← `WP2`, `PDU1`, `PDU2`.
* **Metrics:** Batch jobs finish. Power drops to **1.0 kW**. Temp drops to **58°C**.
* **AI Action:** LLM identifies unnecessary active resources.
* `Command: disconnect_resource(PDU2)` → **Approved**


* **Result:** System returns to a highly efficient single-PDU, single-WP configuration. Dashboard updates in real-time to reflect the pruned graph topology.