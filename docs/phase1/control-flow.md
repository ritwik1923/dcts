# Phase 1 — Control Flow & Sequence Diagrams

> The detailed interaction sequences for telemetry ingest, projection, analysis, and
> actuation. Timing and idempotence are key.

---

## 1. Telemetry ingest flow

```
Sensor (asset-001, temperature, 75.3°C)
    │
    ├─ HTTP POST /assets/asset-001/telemetry
    │
    ▼
┌─────────────────────────────────┐
│ Ingest API Handler              │
│ 1. Validate                     │
│    - asset_id exists?           │
│    - metric_type in enum?       │
│    - value numeric, in range?   │
│    - timestamp not in future?   │
│ 2. Append to events table       │
│    INSERT events(...) → OK      │
│ 3. Return 202 Accepted          │
└─────────────────────────────────┘
    │ sequence_id: 12345
    │
    ▼
┌─────────────────────────────────┐
│ Postgres (durable)              │
│ events table                    │
│ [id=12345, asset_id, ts, v]    │
└─────────────────────────────────┘
    │
    ▼ (every 200 ms)
┌─────────────────────────────────┐
│ Projector polling loop          │
│ Tail cursor: last_id = 12340    │
│ SELECT FROM events              │
│ WHERE id > 12340                │
│ → Found rows 12341–12345        │
└─────────────────────────────────┘
```

**Idempotence:**
- If the same (asset_id, timestamp, metric_type, value) is POSTed twice, it's stored
  as two separate rows in `events` (not de-duped).
- The **projector** handles idempotence: timestamps guard the fold, so re-processing
  the same row is a no-op.

---

## 2. Projection & window-fill flow

```
Projector loop (every 200 ms):

step 1: Load cursor
  SELECT last_processed_event_id FROM projector_cursor → cursor = 12340

step 2: Fetch new rows
  SELECT * FROM events WHERE id > 12340 ORDER BY id LIMIT 1000
  → rows [12341, 12342, ..., 12350] (10 rows)

step 3: Fold each row (idempotent, timestamp-guarded)
  FOR each row:
    asset_id, metric_type, value, event_timestamp = row
    
    # Get current value for this asset + metric
    current_v, current_ts = digital_twin_state[asset_id][metric_type]
    
    # Only update if newer (timestamp-guarded)
    IF event_timestamp > current_ts:
      digital_twin_state[asset_id][metric_type] = {v, ts}
      window[asset_id] += 1  # increment window counter

step 4: Upsert twin state
  FOR each asset that changed:
    UPSERT digital_twin_state
      SET metrics = {...},
          last_updated = NOW(),
          window_full = IF(window[asset_id] >= 30, true, false),
          is_dirty = IF(window_full AND NOT is_dirty, true, is_dirty)

step 5: Advance cursor
  UPDATE projector_cursor SET last_processed_event_id = 12350
  
  ╔══════════════════════════════════════════════════════╗
  ║ If asset window is full (≥30 points):               ║
  ║   → Signal AnalysisScheduler.mark_dirty(asset_id)  ║
  ║   → (In-process channel, or immediate enqueue)      ║
  ╚══════════════════════════════════════════════════════╝

step 6: Loop back to step 1 (every 200 ms)
```

**Window math:**
```
Asset receives 5 readings/s (25 rps / 5 assets)
→ 30-point window fills in ~6 s
→ Projector polls every 200 ms, so it sees ~1 reading per tick

While projector processes windows, AnalysisScheduler (separate thread) is:
  - Checking the dirty set
  - Picking dirty assets
  - Dispatching analysis jobs
```

**Crash recovery:**
```
If the process crashes:
  - cursor stays at 12350 (durable in Postgres)
  - On restart, projector queries cursor and resumes from 12351
  - Re-processes rows 12341–12350 (safe: timestamp-guarded fold is idempotent)
  - Converges to the same digital_twin_state
```

---

## 3. Analysis scheduler (coalesce + worker pool)

```
Analysis loop (separate thread):

state:
  dirty = set()  # assets awaiting analysis
  in_flight = set()  # assets currently being analyzed
  worker_pool = ThreadPoolExecutor(max_workers=5)  # one per asset initially

loop (every 100 ms):
  # Re-queue any asset that was marked dirty mid-analysis
  for each asset in dirty:
    if asset NOT in in_flight:
      in_flight.add(asset)
      dirty.discard(asset)
      worker_pool.submit(analyze_asset, asset)
  
  # Check if any finished
  for each future in finished_futures:
    in_flight.discard(asset_id)
    if asset_id in dirty:
      # Asset was re-marked dirty while analyzing
      # Re-queue it immediately (coalescing)
      worker_pool.submit(analyze_asset, asset_id)


Sequence for asset-001:

Time=0:     Window full for asset-001 → mark_dirty(asset-001)
Time=100ms: Scheduler picks asset-001, submits to pool
            in_flight = {asset-001}

Time=200ms: Asset-001 analysis running (Observe step)
Time=1s:    LLM reasoning (turn 1 of 3, ~10s into 30s)
Time=20s:   LLM reasoning done, physics sim starting
Time=30s:   Physics sim done → Approved
            Store result in action_commands
            in_flight.discard(asset-001)

            (Meanwhile, if a new window filled for asset-001 at time=25s,
             it was added to dirty set)
            
            Since asset-001 is in dirty:
            in_flight.add(asset-001)
            worker_pool.submit(analyze_asset, asset-001)  # Fresh analysis

Time=80s:   Second analysis for asset-001 done
```

**Coalescing logic:**
```
while asset is in_flight:
  if new_window_arrives for that asset:
    mark_dirty(asset)  ← coalesce! don't queue again
  
when analysis_completes(asset):
  if asset is dirty:
    re-analyze immediately (with freshest state)
  else:
    done for this cycle
```

---

## 4. Single asset analysis cycle (ReAct loop)

```
Optimizer.analyze(asset_id="asset-001"):

┌─ Observe (50 ms) ──────────────────────────┐
│ load_asset_state()                          │
│ SELECT * FROM digital_twin_state            │
│ WHERE asset_id = "asset-001"                │
│ → DigitalTwinState{                         │
│     temperature: 75.3°C,                    │
│     humidity: 55%,                          │
│     airflow: 8000 m³/h,                     │
│     power: 4.2 kW                           │
│   }                                         │
│ plus constraints from physics_models table  │
└────────────────────────────────────────────┘
    │
    ▼
┌─ Reason (LLM, ~30 s) ──────────────────────┐
│ Mistral reasoning loop (max 3 turns):      │
│                                            │
│ Turn 1:                                    │
│   Input: "Current state: T=75.3°C, ..."    │
│   LLM: "Temperature is rising; we need..." │
│   LLM calls get_asset_state() → analysis   │
│   LLM: "Now I'll propose increasing air..." │
│   → calls propose_action(                  │
│       action_type="set_airflow",           │
│       target_value=8200,                   │
│       rationale="..."                      │
│     )                                      │
│   → returns proposal_id="prop-xyz123"      │
│                                            │
│ Turn 2:                                    │
│   Input: "Proposal created: prop-xyz123"   │
│   LLM: "I should check if this is safe..." │
│   → calls run_physics_simulation(          │
│       proposal_id="prop-xyz123"            │
│     )                                      │
│   → returns {pass: true, confidence: 0.92} │
│   LLM: "Good! Let me confirm."             │
│                                            │
│ Turn 3: (if needed)                        │
│   LLM concludes: "The proposal is ready."  │
│   → Returns from reasoning loop            │
└────────────────────────────────────────────┘
    │
    ▼
┌─ Act: Physics validation ──────────────────┐
│ (or already done in Turn 2 sim call)       │
│                                            │
│ If LLM called run_physics_simulation():    │
│   Gate verdict already obtained            │
│   pass = true, confidence = 0.92           │
└────────────────────────────────────────────┘
    │
    ▼
┌─ Observe verdict → Final action ───────────┐
│ IF pass == true:                           │
│   action = Approved                        │
│   INSERT action_commands(                  │
│     command_id="cmd-001",                  │
│     status="Approved",                     │
│     proposed_action={...},                 │
│     physics_verdict={pass: true, ...}      │
│   )                                        │
│   → Dispatch to asset                      │
│                                            │
│ ELSE IF pass == false:                     │
│   action = Pending                         │
│   INSERT action_commands(                  │
│     status="Pending",                      │
│     reason="Physics gate rejected: ..."    │
│   )                                        │
│   → Operator review queue                  │
│                                            │
│ ELSE (LLM errored or timed out):           │
│   action = Pending                         │
│   reason="LLM reasoning timeout"           │
└────────────────────────────────────────────┘

Total cycle time: ~50 s (30 s LLM + 20 s sim + overhead)
```

---

## 5. Dispatch flow (Approved actions)

```
After an action is Approved:

┌─────────────────────────────────────┐
│ Dispatch system (in-process or stub)│
│                                     │
│ UPDATE action_commands              │
│ SET status = "Dispatched",          │
│     dispatched_at = NOW()           │
│ WHERE command_id = "cmd-001"        │
│                                     │
│ # In Phase 1: log the action       │
│ # In Phase 2: send to MQTT broker   │
│ #             or control API        │
└─────────────────────────────────────┘
    │
    ▼
┌─────────────────────────────────────┐
│ Asset (eventually receives actuation)
│ e.g., HVAC adjusts airflow          │
└─────────────────────────────────────┘
```

---

## 6. Operator review flow (Pending / Rejected actions)

```
┌─────────────────────────────────────┐
│ Physics gate failed                 │
│ e.g., "Would violate T_max"         │
│                                     │
│ INSERT action_commands(             │
│   status = "Pending"                │
│   rejection_reason = "..."          │
│ )                                   │
└─────────────────────────────────────┘
    │
    ▼
┌─────────────────────────────────────┐
│ Operator Dashboard                  │
│ GET /action_commands?status=Pending │
│                                     │
│ Shows: asset, proposal, reason      │
│ Options: [Approve] [Reject] [Snooze]│
└─────────────────────────────────────┘
    │
    ▼ (if Approve)
┌─────────────────────────────────────┐
│ POST /action_commands/{cmd_id}/approve
│                                     │
│ UPDATE action_commands              │
│ SET status = "Approved",            │
│     operator_notes = "...",         │
│     approved_at = NOW()             │
│                                     │
│ → Dispatch immediately              │
└─────────────────────────────────────┘
```

---

## 7. Replay & recovery (debug flow)

```
Scenario: Projector state got corrupted, or we want to rebuild from scratch.

POST /debug/replay with from_event_id = 0:

┌───────────────────────────────────┐
│ 1. Lock projector                 │
│ 2. Clear digital_twin_state       │
│ 3. Reset cursor to 0              │
│ 4. Re-fold all events from id=1   │
│                                   │
│    SELECT * FROM events           │
│    WHERE id > 0                   │
│    ORDER BY id                    │
│    → Process all rows again       │
│    (timestamp-guarded fold        │
│     ensures idempotence)          │
│                                   │
│ 5. Advance cursor to max(id)      │
│ 6. Unlock projector               │
│                                   │
│ Result: digital_twin_state        │
│         is fully rebuilt          │
└───────────────────────────────────┘
    │
    ▼
Projector resumes normal tail loop from the cursor.
```

---

## 8. Timing summary

| Component | Frequency | Latency |
|-----------|-----------|---------|
| Ingest (POST) | 25 rps | ~10 ms (append only) |
| Projector loop | every 200 ms | ~50 ms per batch |
| Window fill | ~6 s per asset | (30 points at 5 rps) |
| Analysis queue check | every 100 ms | ~5 ms |
| Single analysis cycle | 1 per asset per ~50 s | 30 s LLM + 20 s sim |
| Total refresh per asset | ~50 s (with worker pool) | parallel across 5 assets |

---

## 9. Concurrency & safety

**No locking conflicts because:**
- **Projector:** appends only, no updates; only updates its cursor.
- **Analyzer:** reads twin state (snapshot), doesn't modify it.
- **Twin API:** reads only.
- **Operator API:** writes to `action_commands`, separate from `digital_twin_state`.

**Idempotence guarantees:**
- Projector re-processing is idempotent (timestamp-guarded).
- Analysis is idempotent (each cycle is independent; re-running with stale data is
  fine).
- Action dispatch is idempotent (same command_id, same result).

---

## 10. Error scenarios & recovery

| Scenario | Response | Recovery |
|----------|----------|----------|
| Ingest API crashes | 5xx → client retries | API restarts; events already durable |
| Projector crashes | Projection lag grows | On restart, resumes from cursor (idempotent) |
| LLM timeout (>30s) | Pending(reason="timeout") | Operator reviews; can retry manually |
| Physics sim crashes | Pending(reason="sim failed") | Operator investigates; retry via UI |
| Postgres goes down | All operations block | Infrastructure incident; DBA restores |
| Analysis cycle hangs | (detected via health check) | Operator restarts analyzer thread |

For production Phase 2, add observability: metrics, tracing, alerting on all these.
