# Phase 1 — Architecture (simple, no Kafka)

> Part of [Phase 1](README.md). The simplest infrastructure that still honors CQRS +
> Event Sourcing + a physics-gated ReAct optimizer: **one Postgres database, one
> process, no Kafka, no Redis** — with interface seams to grow into
> [Phase 2](../architecture.md). No application code.

---

## 1. Principles kept from the full design

- **CQRS** — telemetry is appended as immutable events (write path); a projector
  folds them into a derived `digital_twin_state` (read path).
- **Event Sourcing** — the `events` table is the **source of truth**; the twin is a
  rebuildable projection. Replay = re-fold the table.
- **Physics-gated AI** — the LLM proposes; a deterministic physics **simulation**
  validates; only approved actions dispatch.

What changes for Phase 1: **the event transport is just Postgres**, there is **no
Redis**, and everything runs **in one process**.

---

## 2. Components

```
 5 assets × 5 sensors ─~25 rps─▶ POST /assets/{id}/telemetry
                                       │
   ┌─────────────────────────────── one process ───────────────────────────────┐
   │  ┌───────────┐   append    ┌──────────────────┐                            │
   │  │ Ingest API│────────────▶│ events (Postgres) │  ← source of truth        │
   │  └───────────┘   202       └────────┬─────────┘                            │
   │                                     │ tail cursor (last_processed_id)        │
   │                                     ▼ idempotent last-value fold             │
   │                            ┌──────────────────┐    upsert                    │
   │                            │    Projector     │───────────▶ digital_twin_state│
   │                            └────────┬─────────┘             (Postgres)        │
   │                                     │ window full / dirty            ▲ read    │
   │                                     ▼                                │         │
   │                            ┌──────────────────┐                ┌───────────┐  │
   │                            │ Analysis Sched.  │                │ Twin API  │  │
   │                            │ coalesce + pool  │                │ GET /twin │  │
   │                            └────────┬─────────┘                └───────────┘  │
   │                                     ▼ Analyze(asset)  (≈50 s)                  │
   │                  ┌────────────────────┐  tools   ┌──────────────┐             │
   │                  │ Optimizer (ReAct)   │─────────▶│  LLM ≈30 s    │            │
   │                  └─────────┬──────────┘◀─────────│              │             │
   │                            ▼ propose_action       └──────────────┘            │
   │                  ┌────────────────────┐  pass → ActionCommand{Approved}+dispatch│
   │                  │ Physics Simulator   │  fail → {Pending} + operator + training │
   │                  │ ≤20 s, deterministic│                                        │
   │                  └────────────────────┘                                        │
   └────────────────────────────────────────────────────────────────────────────┘
```

| Component | Responsibility | Interface seam (→ Phase 2) |
|-----------|----------------|----------------------------|
| **Ingest API** | `POST /assets/{id}/telemetry` → validate → append to `events` → 202 | — |
| **events (Postgres)** | append-only telemetry log; source of truth | `EventStream` → Kafka |
| **Projector** | in-process; tails a cursor; idempotent last-value fold → `digital_twin_state` | `EventStream` consumer → Kafka consumer group |
| **Twin API** | `GET /twin` reads `digital_twin_state` directly from Postgres | add Redis cache-aside |
| **Analysis Scheduler** | per-asset window/dirty tracking; coalesce; worker pool | `AnalysisQueue` → distributed queue |
| **Optimizer (ReAct)** | per-asset Observe→Reason→Act loop over the LLM | `LLMClient` (already abstract) |
| **Physics Simulator** | deterministic simulation of a proposed action (≤20 s); the gate | `PhysicsSimulator` interface |
| **Actuation / Operator** | persist `ActionCommand`; pass→dispatch, fail→operator + training datum | — |

---

## 3. Transport = Postgres `events` + cursor-tail projector

No Kafka. The projector **tails** the `events` table using a stored cursor — the id
of the last event it folded. On each tick it reads rows after the cursor, folds them,
advances the cursor. A small in-process notify (channel) can shorten latency, but at
25 rps simple polling (e.g. every 200 ms) is more than enough.

```
Projector loop:
   rows = SELECT * FROM events WHERE id > :cursor ORDER BY id LIMIT :batch
   for each event:
       fold: SET metrics[metric] = {v, ts}   IF event.ts > stored ts   (timestamp-guarded)
       upsert digital_twin_state
       if window for this asset reached ~30 points: AnalysisScheduler.mark(asset)
   :cursor = max(id)        ← advance (persisted, so restart resumes)
```

**Why this is enough (and safe):**
- **Durable** — the `events` table is the source of truth; nothing is lost on crash.
- **Resumable** — the cursor is persisted, so a restart continues where it left off.
- **Idempotent** — the timestamp-guarded fold means re-folding a row is a no-op, so
  reprocessing after a crash converges to the same state.
- **Replayable** — set the cursor to 0 (and clear `digital_twin_state`) to **rebuild
  the twin** from the full history — the Event Sourcing guarantee, identical to
  Phase 2's offset reset.

This is the same contract Kafka gives in Phase 2; the `EventStream` interface hides
which one is in use.

---

## 4. Data model (Postgres only)

| Table | Role |
|-------|------|
| `assets` | registry: `asset_id`, `type`, `location`, `metadata`. Add/remove rows to scale the fleet. |
| `events` | append-only telemetry log: `id` (cursor), `asset_id`, `timestamp`, `metric_type`, `value`, `unit`. **Source of truth.** |
| `digital_twin_state` | derived read model, 1:1 with asset: `asset_id`, `metrics` JSONB (`{metric: {v, ts}}`), `last_updated`. |
| `projector_cursor` | single row: the last folded `events.id` (resumable / replay). |
| `action_commands` | actuation log: `Pending` / `Approved` / `Rejected`, proposed_by, target_state, value, rationale, sim result. |
| `physics_models` | per-asset **or** per-asset-type physics parameters/safe limits the simulator uses (asset → type fallback). |
| `training_data` | proposals the gate rejected (proposal, state, sim reason) for later few-shot / fine-tuning. |

No Redis: `GET /twin` reads `digital_twin_state` directly. At this scale Postgres is
instant; a cache is pure Phase-2 optimization.

---

## 5. The analysis pipeline & timing budget

```
ingest (25 rps) ──▶ events ──▶ projector fold ──▶ twin
                                      │ ~30-pt window per asset → mark dirty
                                      ▼
                         Analysis Scheduler (coalesce per asset)
                                      │ worker pool (default size = #assets)
                                      ▼
                      ┌── one cycle per asset (~50 s) ──────────────┐
                      │  ReAct: Observe → Reason (LLM ~30 s)         │
                      │         → Act: propose_action               │
                      │         → Physics Simulation (≤20 s)        │
                      │         → Observe verdict → done            │
                      └─────────────────────────────────────────────┘
```

**Timing budget**

| Stage | Time | Notes |
|-------|------|-------|
| window fill | ~6 s | 30 points at 5 readings/s/asset |
| LLM reasoning | ~30 s | per 30-telemetry window |
| physics simulation | ≤20 s | deterministic, bounded |
| **total cycle** | **~50 s** | per asset |
| steady-state refresh | ~50 s/asset | with worker pool size = #assets (all parallel) |

Because a cycle (~50 s) is far longer than the window-fill (~6 s),
**coalescing is essential**: extra windows that arrive mid-cycle only flag the asset
as dirty; it re-runs once with the freshest data when the current cycle finishes.
This caps work at **one in-flight cycle per asset** regardless of how fast telemetry
arrives.

---

## 6. Scaling for the future (the seams)

Phase 1 is one process and Postgres, but every place that would otherwise bottleneck
sits behind an interface, so Phase 2 is an **adapter swap, not a rewrite**:

| Seam | Phase 1 implementation | Phase 2 implementation |
|------|------------------------|------------------------|
| `EventStream` (append + consume) | Postgres `events` + cursor tail | Kafka produce + consumer group |
| `AnalysisQueue` (enqueue/claim assets) | in-process channel + dirty set | distributed queue (e.g. Redis/Kafka) |
| `TwinReader` | Postgres direct | Redis cache-aside over Postgres |
| `PhysicsSimulator` | in-process simulation | same interface, possibly a service |
| `LLMClient` | one provider | same interface, any provider |

Asset count is a runtime concern (rows in `assets` + worker-pool size), so scaling the
fleet **up or down** needs no code change — only configuration.

See the [Phase 2 architecture](../architecture.md) for the scaled target.
