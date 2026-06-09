# Phase 1 — ReAct Optimizer & Physics Gate

> The LLM reasoning loop, tool calls, and the deterministic physics gate that validates
> every proposal before actuation. Uses **React** for visualization of LLM reasoning.

---

## 1. The ReAct loop: Observe → Reason → Act → Observe

The optimizer runs **once per asset per cycle** (~50 s steady-state). Each cycle is a
bounded ReAct (Reason-Act-Observe) loop:

```
┌──────────────────────────────────────────────────────────────────┐
│ Asset analysis cycle (~50 s total)                               │
│                                                                  │
│  ┌─ Observe ─┐                                                   │
│  │ fetch digital_twin_state                                     │
│  │ from Postgres                                                │
│  │ metrics, last_updated, history                              │
│  └─────┬──────┘                                                  │
│        │                                                         │
│        ▼ "Current state of asset-1: T=75C, RH=55%, Pw=4.2kW"   │
│        │ "Constraints: T_max=78C, PUE_target=1.8"              │
│        │                                                         │
│  ┌─ Reason ─┐ ~30 s LLM inference                              │
│  │ Mistral  │ • parse metrics, detect anomalies                │
│  │ (or swap)│ • reason over root causes                        │
│  │ tool_use │ • propose action with JSON schema                │
│  └─────┬────┘   • max 3 turns (bounded)                        │
│        │                                                         │
│        ▼ propose_action(target_airflow=+5%, rationale="...")   │
│        │                                                         │
│  ┌─ Act  ──┐                                                    │
│  │ Physics │ ≤20 s sim                                          │
│  │ Sim     │ • run model forward 5 min                         │
│  │ (gate)  │ • predict new metrics, PUE, breach risk           │
│  └─────┬───┘                                                    │
│        │                                                         │
│        ▼ { pass: true, new_state: {...}, confidence: 0.92 }    │
│        │ or { pass: false, reason: "violates T_max" }          │
│        │                                                         │
│  ┌─ Observe ─┐                                                  │
│  │ verdict   │ • if pass: Approved + dispatch                  │
│  │ → action  │ • if fail: Pending + operator review + training │
│  └───────────┘                                                  │
└──────────────────────────────────────────────────────────────────┘
```

---

## 2. Tool schemas (LLM tool_use)

The LLM has access to **four tools** via JSON schema. Each tool returns structured
data that the LLM uses in the next reasoning turn.

### Tool 1: `get_asset_state`
**Purpose:** Fetch current metrics and history for the asset.

```json
{
  "name": "get_asset_state",
  "description": "Fetch the current DigitalTwinState for an asset, including historical context.",
  "inputSchema": {
    "type": "object",
    "properties": {
      "asset_id": {
        "type": "string",
        "description": "Asset UUID (e.g., 'asset-001')"
      },
      "lookback_minutes": {
        "type": "number",
        "description": "How far back to fetch historical metrics (default 30)",
        "default": 30
      }
    },
    "required": ["asset_id"]
  }
}
```

**Response:**
```json
{
  "asset_id": "asset-001",
  "type": "hvac-cooler",
  "location": "row-a",
  "current": {
    "temperature_c": 75.3,
    "humidity_pct": 55,
    "airflow_m3_h": 8000,
    "vibration_hz": 120,
    "power_kw": 4.2
  },
  "last_updated": "2026-06-08T14:32:45Z",
  "constraints": {
    "temp_max_c": 78,
    "humidity_max_pct": 70,
    "power_max_kw": 6.0,
    "pue_target": 1.8
  },
  "history_last_30m": [
    { "timestamp": "2026-06-08T14:02:00Z", "temperature_c": 73.1, ... },
    ...
  ]
}
```

---

### Tool 2: `propose_action`
**Purpose:** The LLM proposes a control action. The tool validates the schema but does
not execute; the result feeds back into reasoning to let the LLM refine or confirm.

```json
{
  "name": "propose_action",
  "description": "Propose a control action for this asset. The action will be simulated and validated by physics before any actuation.",
  "inputSchema": {
    "type": "object",
    "properties": {
      "asset_id": { "type": "string" },
      "action_type": {
        "type": "string",
        "enum": ["set_airflow", "set_power_limit", "schedule_maintenance"],
        "description": "Type of action"
      },
      "target_value": {
        "type": "number",
        "description": "Target value (airflow in m³/h, power in kW, or schedule in hours)"
      },
      "rationale": {
        "type": "string",
        "description": "Why this action is proposed (for the operator review log)"
      }
    },
    "required": ["asset_id", "action_type", "target_value", "rationale"]
  }
}
```

**Response:**
```json
{
  "proposal_id": "prop-xyz123",
  "asset_id": "asset-001",
  "action_type": "set_airflow",
  "target_value": 8500,
  "rationale": "Temperature trending up; increase airflow to cool row-a",
  "status": "ready_for_simulation"
}
```

---

### Tool 3: `run_physics_simulation`
**Purpose:** The gate. Simulates a proposed action over the next N minutes and returns
whether it stays within constraints.

```json
{
  "name": "run_physics_simulation",
  "description": "Simulate the proposed action over the next 5 minutes. Returns pass/fail and predicted state.",
  "inputSchema": {
    "type": "object",
    "properties": {
      "proposal_id": {
        "type": "string",
        "description": "The proposal_id from propose_action"
      },
      "simulation_minutes": {
        "type": "number",
        "description": "How far forward to simulate (default 5)",
        "default": 5
      }
    },
    "required": ["proposal_id"]
  }
}
```

**Response (pass):**
```json
{
  "proposal_id": "prop-xyz123",
  "pass": true,
  "confidence": 0.92,
  "predicted_state": {
    "temperature_c": 75.8,
    "humidity_pct": 54,
    "airflow_m3_h": 8500,
    "power_kw": 4.5
  },
  "constraint_margins": {
    "temp_to_max_c": 2.2,
    "humidity_to_max_pct": 16,
    "power_to_max_kw": 1.5
  },
  "rationale": "Safe within all constraints; airflow increase cools asset smoothly."
}
```

**Response (fail):**
```json
{
  "proposal_id": "prop-xyz123",
  "pass": false,
  "confidence": 0.88,
  "reason": "Predicted temperature would reach 79.5°C, violating T_max=78°C",
  "constraint_violations": ["temp_max_c"],
  "suggested_alternative": {
    "action_type": "set_airflow",
    "target_value": 8200,
    "rationale": "A gentler increase avoids overshoot."
  }
}
```

---

### Tool 4: `get_analytics`
**Purpose:** Optional deeper analytics (error budgets, training data, past proposals).
Allows the LLM to learn from history.

```json
{
  "name": "get_analytics",
  "description": "Retrieve analytics for this asset (error budget, past actions, rejection patterns).",
  "inputSchema": {
    "type": "object",
    "properties": {
      "asset_id": { "type": "string" },
      "query": {
        "type": "string",
        "enum": ["error_budget", "past_actions", "rejection_patterns"],
        "description": "What analytics to fetch"
      }
    },
    "required": ["asset_id", "query"]
  }
}
```

**Response:**
```json
{
  "asset_id": "asset-001",
  "query": "rejection_patterns",
  "results": [
    {
      "proposal_id": "prop-abc001",
      "action_type": "set_airflow",
      "target_value": 9000,
      "rejection_reason": "Would increase vibration beyond safe limits",
      "timestamp": "2026-06-07T10:15:00Z"
    }
  ],
  "insight": "Airflow actions > 8600 have high rejection rate on this asset; prefer smaller steps."
}
```

---

## 3. Bounded reasoning loop

The ReAct loop is **bounded** to avoid infinite LLM loops:

```
max_turns = 3  (configurable per asset or globally)
current_turn = 0

while current_turn < max_turns and not done:
    current_turn += 1
    
    # LLM sees:
    # - current state (from get_asset_state)
    # - any previous tool results
    # - constraints and history
    
    if LLM calls a tool:
        result = execute_tool(tool_name, tool_args)
        # result goes back into the next LLM context
    
    if LLM calls propose_action:
        # Remember it for the gate
        proposed = result
    
    if LLM calls run_physics_simulation:
        sim_result = result
        if sim_result.pass:
            done = true
            action = Approved(proposed, sim_result)
        else:
            # LLM can refine and loop, or accept failure
            if current_turn >= max_turns:
                done = true
                action = Pending(proposed, sim_result.reason)

if not done:
    action = Pending(reason="Max reasoning turns reached without approval")
```

**Why bounded:**
- Prevents runaway LLM token consumption.
- Ensures every cycle completes in ≤30 s (LLM quota).
- Operator always has a deterministic SLO.

---

## 4. Timing budget: 30 s LLM + 20 s gate

| Stage | Time | Notes |
|-------|------|-------|
| Load asset state (DB query) | ~50 ms | Postgres direct |
| LLM reasoning (≤3 turns) | ~30 s | network + inference |
| Physics simulation (5 min forward model) | ≤20 s | deterministic; bounded complexity |
| Dispatch / store result | ~100 ms | Postgres upsert |
| **Total cycle** | **~50 s** | per asset, in parallel (worker pool) |

---

## 5. Concurrency & per-asset coalescing

Multiple assets are analyzed **in parallel** using a worker pool:

```
Worker Pool (default size = #assets):
  [Worker-1] ──▶ Analyze asset-1
  [Worker-2] ──▶ Analyze asset-2
  [Worker-3] ──▶ Analyze asset-3
  [Worker-4] ──▶ Analyze asset-4
  [Worker-5] ──▶ Analyze asset-5

If a new window arrives for asset-1 while it's already analyzing:
  → mark asset-1 "dirty"
  → when analysis finishes, re-queue asset-1 (re-fetch fresh state, re-run)

This caps queue depth at #assets and ensures no asset waits >50s for re-analysis.
```

**In pseudo-code:**
```python
class AnalysisScheduler:
    def __init__(self, num_workers=5):
        self.pool = ThreadPoolExecutor(max_workers=num_workers)
        self.dirty = set()  # assets awaiting re-analysis
        self.in_flight = set()
    
    def mark_dirty(self, asset_id):
        self.dirty.add(asset_id)
    
    def schedule_analysis(self):
        # Pull from dirty set; if empty, pull from periodic sweep
        if self.dirty:
            asset_id = self.dirty.pop()
            if asset_id not in self.in_flight:
                self.in_flight.add(asset_id)
                self.pool.submit(self._analyze, asset_id)
    
    def _analyze(self, asset_id):
        try:
            result = Optimizer.analyze(asset_id)
            # store result in action_commands
        finally:
            self.in_flight.discard(asset_id)
            if asset_id in self.dirty:
                # Immediately re-queue
                self.schedule_analysis()
```

---

## 6. React visualization (frontend)

A **React UI** displays the ReAct loop in real-time:

```
┌─────────────────────────────────────────┐
│ Asset-1 Analysis                        │
│ Cycle: 47 s / 50 s                      │
├─────────────────────────────────────────┤
│                                         │
│ [1] Observe — DONE ✓                    │
│     Current: T=75.3°C, RH=55%, Pwr=4.2kW
│                                         │
│ [2] Reason — IN PROGRESS ⏳ (15 s)      │
│     Mistral turn 1/3                    │
│     Thinking: "Temperature stable,     │
│     slight humidity trend..."           │
│                                         │
│ [3] Act — pending                      │
│ [4] Observe → Verdict — pending        │
│                                         │
├─────────────────────────────────────────┤
│ Tool calls:                             │
│ • get_asset_state(...) — done ✓        │
└─────────────────────────────────────────┘
```

The React UI polls `/twin/{asset_id}?include_last_analysis=true` and updates in real
time, showing:
- Current LLM turn (1/3, 2/3, etc.)
- Predicted outcome (pass/fail from simulation)
- Tool calls and results
- Final verdict (Approved / Pending / Rejected)

---

## 7. Error handling

**LLM errors (timeout, malformed tool call):**
```
if LLM exceeds 30 s:
    → force completion: Pending(reason="LLM timeout")
    → log for operator + training data

if LLM tool_call is malformed:
    → LLM sees error in next turn context
    → if error persists, abandon: Pending(reason="Invalid reasoning")
```

**Physics simulator errors (crash, timeout):**
```
if sim exceeds 20 s:
    → Pending(reason="Physics sim timeout")
    → operator investigates

if sim crashes:
    → Pending(reason="Sim failed")
    → human-in-loop required
```

**Idempotence:**
- Every `propose_action` is assigned a unique `proposal_id`.
- If analysis restarts (e.g., after crash), same asset re-analyzes with fresh state
  (idempotent, not duplicate).
- Actions are stored with idempotency keys so dispatch doesn't double-execute.

---

## 8. LLM cost & decoupling from load

**Key insight:** LLM cost is decoupled from ingest rate.

```
Ingest rate: 25 rps → 1500 events/min
Per asset: 5 rps

Analysis frequency: ~1 per 50 s per asset
= ~1.2 analyses/min per asset
× 5 assets = ~6 analyses/min total

Cost per analysis: 1 LLM call (~30 s) + 1 sim (~20 s)

Total LLM calls/day: 6 analyses/min × 1440 min = ~8640 calls
Cost: stable, independent of whether ingest is 5 rps or 50 rps
(more ingest just fills windows faster, triggering re-coalesce)
```

This is why Phase 1 can run the LLM synchronously in one process without exploding
costs or latency.

---

## 9. Future: LLM provider abstraction

The `LLMClient` interface allows swapping providers:

```python
class LLMClient(ABC):
    @abstractmethod
    def reason(self, 
               state: DigitalTwinState,
               constraints: Dict,
               tools: List[ToolSchema],
               max_turns: int = 3) -> ReasoningResult:
        """
        Returns proposal + final verdict or error.
        """
        pass

# Phase 1: Mistral
class MistralClient(LLMClient):
    def reason(self, ...): ...

# Phase 2: Anthropic, OpenAI, local LLM, etc. — swap it in
```

See [architecture.md §6](architecture.md#6-scaling-for-the-future-the-seams) for the
full seam strategy.
