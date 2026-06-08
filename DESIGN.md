# DCTS — Data Center Twin Service

A **CQRS / Event-Sourced digital twin** for data-center assets, with a **Kafka**
event backbone and an **LLM optimizer** (ReAct loop) gated by deterministic physics
rules. This is the design entry point — *no application code is written yet*.

> **Status:** design only. This repo currently contains documentation and a planned
> layout. Nothing here is executable.

---

## The core idea in one paragraph

Physical assets (Sensor, HVAC, PDU, Server) emit high-volume **telemetry**. Those
events are the source of truth on the **write path** (a Kafka log). A **projector**
folds them into a derived **read model** — `DigitalTwinState` (room temp, PUE, …) —
in Postgres, cached hot in Redis. An **AI optimizer** watches the read model and
*proposes* actuation; a **deterministic `ValidationModel`** (physics safe-limits) is
the safety **gate**. The division of labor: **the LLM proposes, physics validates,
only approved actions dispatch.** The AI is an agent running a **ReAct
(Reason → Act → Observe)** loop where the gate's verdict is the Observation.

```
 sensors ─POST─▶ Ingest ─produce─▶ KAFKA (telemetry.events, key=asset_id)
                                      │ consume (group)
                                      ▼
                                  Projector ──▶ DigitalTwinState ──▶ Redis / Postgres ──▶ GET /twin
                                      │ breach?
                                      ▼
                                  Coalescer (debounce) ──▶ Optimizer (ReAct + Mistral)
                                                               │ propose_action
                                                               ▼
                                                   Validation gate ── pass → dispatch
                                                                   └─ fail → operator + retrain
```

---

## Document index

| Document | What it covers |
|----------|----------------|
| **[docs/architecture.md](docs/architecture.md)** | Backend engineering architecture — CQRS+ES, **Kafka as the event log**, topics & partitioning, consumer groups, the service/bounded-context map, data stores, scaling, SOLID/DRY. |
| **[docs/code-flow.md](docs/code-flow.md)** | The control/sequence flows — ingest, projection, AI analysis, the ReAct loop, the actuation gate, and replay/rebuild. |
| **[docs/llm-react.md](docs/llm-react.md)** | How the LLM uses **ReAct** — the bounded loop, the Mistral `LLMClient` seam, the four tool **JSON schemas**, the gate-as-Observation, error handling, and why LLM cost is decoupled from load. |
| **[docs/testing.md](docs/testing.md)** | **Test engineering architecture** (L0–L5), testcontainers + fakes, the `cmd/loadgen` 1000 req/sec simulation, the AI-under-load proof, the SLO table, and CI stages. |

---

## Key decisions

| Decision | Choice | Why |
|----------|--------|-----|
| Event transport | **Kafka as the event log** (source of truth) | Single write on ingest → no dual-write problem; replay = offset reset; partitions = parallelism. Alt: outbox + Debezium CDC (only if Postgres must also be synchronous truth). |
| Partition key | `asset_id` | Per-asset ordering for correct last-value projection. |
| Read cache | Redis **cache-aside**; projector **invalidates** (`DEL`) | Projector independent of Redis; no stale reads. |
| Delivery | **At-least-once + idempotent projector** | Simpler than EOS; redelivery & replay are safe by construction. |
| AI provider | **Mistral** behind an `LLMClient` interface | Function-calling; the interface keeps the loop testable and provider-swappable. |
| Actuation gate | pass → **auto-dispatch**; fail → **operator + retrain** | Physics is the fast autonomous path; a human only enters on rejection, and the reason trains the agent. |
| AI trigger | **Hybrid**: event-driven breach flag + periodic sweep, **coalesced per asset** | Bounds LLM calls to *# anomalous assets*, independent of ingest rate. |

---

## Tech stack

- **Go** (services), **REST** now / gRPC deferred.
- **Kafka** — event backbone (telemetry log, optional command-audit stream).
- **PostgreSQL** — durable read model + relational stores (assets, action_commands,
  validation_models, training_data).
- **Redis** — hot cache for `DigitalTwinState`.
- **Mistral API** — the ReAct optimizer's LLM.

---

## Planned repository layout

```
cmd/
  api/        HTTP server: ingest producer, twin read API, /stats; runs projector + coalescer + sweep
  optimize/   run one ReAct optimization pass for an asset (CLI)
  replay/     rebuild DigitalTwinState by resetting the consumer group to earliest
  loadgen/    synthetic 1000 req/sec generator with anomaly injection
internal/
  ingest/     HTTP → validate → Kafka producer
  projector/  Kafka consumer group → idempotent fold → twin upsert → Redis invalidate → breach flag
  twin/       read model + cache-aside reader + GET /twin
  validation/ pure Decide(rules, proposal, state) gate; per-asset → type lookup
  actuation/  ActionCommand lifecycle; pass→dispatch, fail→operator + training datum
  optimizer/  ReAct agent + Mistral LLMClient + the four tools
  analysis/   coalescer (per-asset debounce + worker pool) + periodic sweep
  platform/   Kafka/Postgres/Redis clients, config, migrations, metrics
```

See **[docs/architecture.md](docs/architecture.md)** for the responsibilities of each.
