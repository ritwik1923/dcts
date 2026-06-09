# Phase 1 — Quick Reference Guide

> A one-page summary of Phase 1 design, system parameters, key flows, and where to
> find details.

---

## System at a glance

```
5 assets (× 5 sensors each)
   │ ~25 rps total
   ▼
HTTP Ingest (POST /assets/{id}/telemetry)
   │
   ▼ append-only
Postgres events table (source of truth)
   │
   ▼ tail + fold (idempotent, timestamp-guarded)
DigitalTwinState (Postgres; direct, no cache)
   │
   ├─→ GET /twin (read path)
   │
   └─→ Window full? (≥30 points)
         │
         ▼
      AnalysisScheduler (coalesce + worker pool)
         │
         ▼ 1 per asset per ~50 s
      Optimizer (ReAct loop)
         │
         ├─ LLM reasoning (Mistral, ~30 s)
         │  └─ tool calls: get_asset_state, propose_action, get_analytics
         │
         └─ Physics sim (deterministic gate, ≤20 s)
            ├─ pass → Approved + dispatch
            └─ fail → Pending (operator review)
```

---

## Key parameters

| Parameter | Value | Rationale |
|-----------|-------|-----------|
| Assets | 5 (scale ↑ or ↓ with config) | Small fleet, testing-friendly |
| Sensors per asset | 5 (T, RH, airflow, vibration, power) | Common data-center metrics |
| Ingest rate | ~25 rps total (5 rps/asset) | Real-time stream, not big-data |
| LLM latency | ~30 s per 30 telemetry points | Optimization, not control |
| Physics gate | ≤20 s | Deterministic, bounded, safe |
| Analysis cycle | ~50 s (30s LLM + 20s sim) | Per asset, parallel (worker pool) |
| Window fill | ~6 s | 30 points at 5 rps/asset |
| Transport | Postgres only (no Kafka) | Simple, one process |
| Cache | None (no Redis) | Postgres is instant at this scale |
| State model | CQRS + Event Sourcing | Telemetry is immutable log; twin is derived |

---

## Core design principles

1. **CQRS:** Write path = telemetry appended to `events`; read path = `digital_twin_state`
   (derived).
2. **Event Sourcing:** `events` is source of truth; replay = reset cursor + re-fold.
3. **Physics-gated AI:** LLM proposes → deterministic simulator validates → only
   approved actions dispatch.
4. **Idempotence:** All components are replay-safe (timestamp-guarded fold).
5. **Simplicity first:** One process, Postgres only; scalability seams hide future
   complexity (Phase 2).
6. **React visualization:** Real-time LLM reasoning loop shown in browser.

---

## Critical flows

### Ingest → Twin (fast path)
```
POST /assets/asset-001/telemetry
  ↓
validate + append to events
  ↓
202 Accepted (durable)
  ↓
Projector polls (every 200 ms)
  ↓
fold rows into digital_twin_state
  ↓
GET /assets/asset-001/twin sees update (~200–500 ms after ingest)
```

### Analysis (slow path, ~50 s)
```
Window full for asset (≥30 points) → mark dirty
  ↓
AnalysisScheduler picks dirty asset, submits to worker pool
  ↓
Optimizer:
  1. Observe (fetch twin state)
  2. Reason (LLM, ≤3 turns, ~30 s)
  3. Act (Physics sim, ≤20 s)
  4. Observe verdict → Approved/Pending
  ↓
Store in action_commands
  ↓
If Approved: dispatch to asset
If Pending: operator review queue
```

### Coalescing (key to scaling)
```
Asset-001 analysis running (in_flight)
  ↓
New window arrives → mark dirty (don't queue again)
  ↓
First analysis completes
  ↓
Check if dirty: YES
  ↓
Re-queue immediately (fresh state)

Result: One cycle per asset per ~50 s, coalesced.
No queue buildup.
```

---

## API endpoints (quick reference)

| Endpoint | Method | Purpose |
|----------|--------|---------|
| `/assets/{id}/telemetry` | POST | Ingest sensor reading (202 Accepted) |
| `/assets/{id}/twin` | GET | Get current state + metrics |
| `/twins` | GET | Snapshot of all twins (dashboard) |
| `/assets/{id}/analyses` | GET | Analysis history (paginated) |
| `/action_commands` | GET | Operator review queue |
| `/action_commands/{id}/approve` | POST | Operator approves action |
| `/action_commands/{id}/reject` | POST | Operator rejects action |
| `/assets` | GET/POST | Asset registry (add/remove) |
| `/health` | GET | Liveness probe |
| `/debug/projector_cursor` | GET | Projector state (lag monitoring) |
| `/debug/replay` | POST | Rebuild twin from events |

See [api.md](api.md) for full schema & error codes.

---

## Data model (Postgres)

| Table | Role | Append-only? |
|-------|------|------------|
| `events` | Telemetry log | ✓ Yes (source of truth) |
| `digital_twin_state` | Projector output | ✗ Upsert (derived) |
| `assets` | Registry | ✗ (admin-only) |
| `action_commands` | Actuation log | ✓ Append (+ status updates) |
| `projector_cursor` | Projector state | ✗ Singleton update |
| `physics_models` | Physics parameters | ✗ Admin config |
| `training_data` | Rejected proposals | ✓ Append (for fine-tuning) |

See [data-model.md](data-model.md) for schema, indexes, queries.

---

## ReAct loop (LLM + tools)

**Tools available to LLM:**
1. `get_asset_state(asset_id, lookback_minutes?)` → current metrics, history, constraints
2. `propose_action(asset_id, action_type, target_value, rationale)` → proposal_id
3. `run_physics_simulation(proposal_id, simulation_minutes?)` → {pass, confidence,
   predicted_state}
4. `get_analytics(asset_id, query)` → error_budget, past_actions, rejection_patterns

**Loop:**
```
Turn 1: Observe current state → Reason ("Temp rising, need cooling...") → Call tools
Turn 2: Process tool results → Propose action → Simulate
Turn 3: (if needed) Refine or confirm

Max 3 turns per asset analysis (bounded cost).
If LLM exceeds 30 s: → Pending(reason="timeout").
If sim fails or exceeds 20 s: → Pending.
```

See [ai-react.md](ai-react.md) for tool schemas, loop logic, React UI.

---

## Timing budget (per asset)

| Component | Time |
|-----------|------|
| Load state | ~50 ms |
| LLM reasoning (1–3 turns) | ~30 s |
| Physics simulation | ≤20 s |
| Dispatch / store | ~100 ms |
| **Total** | **~50 s** |

**Key insight:** Cycles are serial per asset, but **parallel across 5 assets** → 5 cycles
in ~50 s with worker pool size = 5.

---

## Error handling & recovery

| Failure | Response | Recovery |
|---------|----------|----------|
| Ingest API crash | HTTP 5xx → client retries | API restarts; events durable |
| Projector crash | Projection lag grows | On restart: resumes from cursor (idempotent) |
| LLM timeout | Pending + operator review | Manual retry via UI |
| Physics sim error | Pending | Operator investigates |
| Postgres down | All operations block | DBA infrastructure incident |
| Crash mid-analysis | Analysis state lost | On restart: re-analyzes with fresh state (idempotent) |

**Idempotence guarantee:** Timestamp-guarded fold means reprocessing rows is safe.

---

## Test strategy

- **Unit tests:** Data model idempotence, timestamp-guarded fold, ReAct bounded loop.
- **Integration tests:** Ingest → projector → twin, scheduler coalescing, analysis
  + mock LLM.
- **System tests:** **25 rps × 300 s load**, projector lag < 100 ms, all analyses
  ≤ 50 s.
- **E2E:** Full stack, rare (manual testing preferred).

**SLOs:**
- Ingest p99 latency: < 50 ms
- Projector lag: < 100 ms
- Analysis cycle: ≤ 50 s
- Analyses/min: ≥ 6 total (~1 per asset)
- No 5xx errors

See [testing.md](testing.md) for full test pyramid, fixtures, load simulation, CI gates.

---

## Scaling for Phase 2 (the seams)

Every bottleneck is behind an interface (adapter pattern):

| Seam | Phase 1 | Phase 2 |
|------|---------|---------|
| EventStream | Postgres cursor tail | Kafka consumer group |
| AnalysisQueue | In-process dirty set | Distributed queue (Redis/Kafka) |
| TwinReader | Postgres direct | Redis cache-aside |
| PhysicsSimulator | In-process | Same interface (or external service) |
| LLMClient | Abstract interface | Swap providers (Mistral → Anthropic, etc.) |

Asset count is configuration; fleet size ↑/↓ needs no code change.

See [architecture.md §6](architecture.md#6-scaling-for-the-future-the-seams) for seam details.

---

## Document map

- **[README.md](README.md)** ← You are here
- **[architecture.md](architecture.md)** — System design, components, data model overview, seams.
- **[data-model.md](data-model.md)** — Full Postgres schema, tables, indexes, queries.
- **[api.md](api.md)** — REST endpoints, request/response schemas, error codes.
- **[ai-react.md](ai-react.md)** — LLM loop, tool schemas, reasoning, React visualization.
- **[control-flow.md](control-flow.md)** — Sequence diagrams, ingest → analysis → dispatch, crash recovery.
- **[testing.md](testing.md)** — Test pyramid, load simulation, SLOs, CI gates, checklist.

---

## Quick start for developers

1. **Read:** [README.md](README.md) (overview) → [architecture.md](architecture.md)
   (system design).
2. **Understand:** [control-flow.md](control-flow.md) (sequences).
3. **Implement:** Use [data-model.md](data-model.md) for schema + [api.md](api.md) for
   endpoints.
4. **Test:** Follow [testing.md](testing.md) test pyramid.
5. **Debug:** Check [control-flow.md](control-flow.md) error scenarios + diagnostics
   endpoints.

---

## Key decisions & trade-offs

| Decision | Why Phase 1? | Why not Phase 2? |
|----------|-------------|-----------------|
| No Kafka | Simple, one process, Postgres durable | Scales to 1000s assets, > 1000 rps |
| No Redis | Postgres is instant at 25 rps | Cache hits reduce DB load at scale |
| In-process worker pool | No external queue infrastructure | Distributed worker pool for many assets |
| Synchronous LLM calls | One-at-a-time reasoning; bounded cost | Event-driven, streaming results |
| Timestamp-guarded fold | Idempotence without locking | Conflict resolution at scale |
| Operator approval gate | Safety: humans validate physics gate | Auto-approve or strict SLAs |

---

## Next steps (Phase 2)

- [ ] Kafka event stream (topic partitioning by asset).
- [ ] Redis read cache (cache-aside pattern).
- [ ] Distributed worker queue (Kafka or Redis Streams).
- [ ] Consumer groups + horizontal scaling.
- [ ] Event-driven triggers (breach, predictive alerts).
- [ ] Streaming results from LLM (async notifications).
- [ ] Multi-region replication (disaster recovery).

