# Phase 1 — Simple DCTS (no Kafka)

> The first, deliberately simple build of [DCTS](../../DESIGN.md). Sized for a handful
> of assets at low rate, **no Kafka and no Redis**, but built with seams so it grows
> into the [Phase 2 / Kafka design](../architecture.md) without rewriting domain logic.
> Documentation only — no application code.

---

## What Phase 1 is

A digital twin for a small fleet of data-center assets. Each asset streams sensor
telemetry over HTTP; the system folds it into a derived **DigitalTwinState**, and a
**ReAct LLM optimizer** periodically analyzes each asset and proposes actuation. A
**physics simulation** validates every proposal before anything is dispatched.

The same domain as Phase 2 (CQRS + a ReAct optimizer gated by physics) — just the
**simplest possible infrastructure**: one Postgres database, one process.

---

## Parameters

| Parameter | Value |
|-----------|-------|
| Assets | **5** (× **5** sensors each) — **configurable up or down** |
| Sensors / metrics | Temperature, Humidity, Airflow, Vibration, Power_kW |
| Ingest rate | **~25 rps** total |
| LLM analysis | **≈ 30 s** per **30-telemetry** window |
| Physics simulation gate | **≤ 20 s** on the AI's proposed action |
| One analysis cycle | **≈ 50 s** (30 s LLM + 20 s simulation) |
| Transport | **no Kafka** |
| Cache | **no Redis** (direct Postgres reads) |

---

## At a glance

```
 5 assets × 5 sensors
   │  ~25 rps
   ▼
 POST /assets/{id}/telemetry
   │
 ┌─Ingest API──────────────┐
 │ validate → append       │
 └─────────┬───────────────┘
           ▼
   ┌──────────────────┐   Postgres = source of truth
   │  events (append) │◀──────────────────────┐
   └────────┬─────────┘                        │ replay = reset cursor
            │ tail cursor (last-processed id)   │
            ▼ idempotent last-value fold        │
   ┌──────────────────┐                         │
   │   Projector      │──upsert────────────────┴─▶ digital_twin_state ──▶ GET /twin
   │  (in-process)    │
   └────────┬─────────┘
            │ ~30-pt window full / asset "dirty"
            ▼
   ┌──────────────────┐  per-asset coalescing + worker pool (default size = #assets)
   │ Analysis Sched.  │
   └────────┬─────────┘
            ▼ Analyze(asset)            cycle ≈ 50 s
   ┌────────────────────────┐  tool calls   ┌──────────────┐
   │  Optimizer (ReAct)      │──────────────▶│  LLM  ≈30 s   │
   │  observe→reason→act     │◀──────────────│              │
   └───────────┬────────────┘   results      └──────────────┘
               ▼ propose_action
   ┌────────────────────────┐  pass → Approved + dispatch
   │ Physics Simulator ≤20 s │  fail → Pending + operator + training datum
   │ (deterministic gate)    │
   └────────────────────────┘
```

---

## The control loop & why the timing works

The AI loop is **slow on purpose** (optimization, not real-time control). The key is
that the fast telemetry stream and the slow analysis loop are decoupled, and
**coalescing** keeps the loop bounded:

```
25 rps / 5 assets = 5 readings/s/asset → a 30-point window fills every ~6 s
but one cycle = ~50 s (30 s LLM + 20 s simulation)
⇒ while a cycle runs, new windows just mark the asset "dirty" (coalesced)
⇒ each asset re-analyzes ≈ every 50 s; a 5-worker pool runs all 5 in parallel
⇒ ~6 analyses/min total — one process + Postgres handles it comfortably
scaling: A assets, W workers → refresh ≈ ceil(A/W) × 50 s
```

See [architecture.md](architecture.md) for the full timing budget and
[ai-react.md](ai-react.md) for the loop itself.

---

## Document index (Phase 1)

| Document | Covers |
|----------|--------|
| **[architecture.md](architecture.md)** | The simple no-Kafka/no-Redis architecture: ingest, the cursor-tail projector, Postgres data model, the analysis pipeline + timing budget, and the seams that grow into Phase 2. |
| **[data-model.md](data-model.md)** | Complete Postgres schema: `assets`, `events` (append-only log), `digital_twin_state` (projector output), `action_commands`, physics models, and training data. Queries and indexes. |
| **[ai-react.md](ai-react.md)** | The ReAct optimizer + the **physics-simulation gate**, timing (30 s LLM + 20 s sim), concurrency & per-asset coalescing, React visualization, and the four tool JSON schemas. |
| **[api.md](api.md)** | REST API specification: telemetry ingest (`POST /assets/{id}/telemetry`), twin query (`GET /assets/{id}/twin`), analysis history, action commands (operator review), asset registry, health checks, and debugging endpoints. |
| **[control-flow.md](control-flow.md)** | Detailed sequence diagrams: telemetry ingest → projector → twin, window fill, analysis scheduler (coalesce + worker pool), single-asset ReAct cycle, dispatch flow, operator review, replay & recovery, error scenarios. |
| **[testing.md](testing.md)** | Test strategy: pyramid (unit / integration / system / E2E), fixtures (Postgres testcontainers, fake LLM, fake simulator), load simulation (**25 rps × 300 s**), **timing-aware SLOs**, CI gates, and operator checklist. |

---

## What's deferred to Phase 2 (the scale-out target)

Everything that adds infrastructure for scale is intentionally **out of scope** here
and lives in the [Phase 2 docs](../architecture.md):

| Concern | Phase 1 | Phase 2 |
|---------|---------|---------|
| Event transport | Postgres `events` + cursor-tail projector | **Kafka** event log + consumer group |
| Read cache | none | **Redis** cache-aside |
| Projector scaling | one in-process loop | consumer group (≤ partition count) |
| Analysis scaling | worker pool in one process | distributed worker queue |
| AI trigger | window + periodic, coalesced | event-driven breach + sweep, coalesced |

The seams that make this a swap rather than a rewrite — `EventStream`,
`AnalysisQueue`, `PhysicsSimulator`, `LLMClient` — are described in
[architecture.md](architecture.md) §scalability.
