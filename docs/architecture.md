# Backend Engineering Architecture

> Part of the [DCTS design](../DESIGN.md). Covers the system shape, the Kafka event
> backbone, the service map, data stores, and how it scales. No application code.

---

## 1. CQRS + Event Sourcing

The write side and read side have different shapes, stores, and scaling needs, so we
split them (**CQRS**). The event log is the source of truth; the read model is a
disposable, rebuildable projection (**Event Sourcing**).

- **Write path** — telemetry events (and gated actuation) are appended to a Kafka
  log. Immutable facts.
- **Read path** — a projector folds events into `DigitalTwinState`, a query-optimized
  per-asset snapshot (Postgres durable, Redis hot).

The read model can always be **rebuilt** by replaying the log — the headline benefit
of ES, and the system's strongest correctness test (see
[testing.md](testing.md) and [code-flow.md](code-flow.md) Flow F).

---

## 2. Transport: Kafka as the event log (source of truth)

Ingest produces **directly** to Kafka. This is a **single write** — no second write
to a database in the same operation — so there is **no dual-write problem**. The
projector is a **consumer group**; replay is an **offset reset**.

```
 sensors / loadgen          ┌──────────────────────────── DCTS ───────────────────────────────┐
  1000 readings/s           │  WRITE PATH (CQRS)                     READ PATH (CQRS)          │
        │                   │ ┌───────────┐  produce    ┌──────────────────┐   ┌───────────┐  │
        └─ POST /telemetry ─┼▶│  Ingest   │────────────▶│  KAFKA            │   │  Twin API │  │
                            │ │ (producer)│ key=asset_id│  telemetry.events │   │ GET /twin │  │
                            │ └─────┬─────┘  202 (async)│  (N partitions)   │   └─────┬─────┘  │
                            │       │                   └────────┬─────────┘         │ read    │
                            │                          consume   │ partitions 0..N   ▼         │
                            │                            group   │            ┌───────────┐    │
                            │                     ┌──────────────┴──────┐     │  Redis    │    │
                            │                     │     Projector       │     │  (hot)    │    │
                            │                     │  consumer · idem-   │     └─────┬─────┘    │
                            │                     │  potent last-value  │           │ miss     │
                            │                     │  fold               │──upsert──▶┌───────────┐
                            │                     └─────────┬───────────┘  +DEL kv  │ Postgres  │
                            │                               │ breach?              │ twin_state│
                            │                               ▼                      │ (durable) │
                            │                       ┌──────────────┐               └───────────┘
                            │                       │  Coalescer   │  ◀── periodic Sweep
                            │                       │ per-asset    │      (drift safety net)
                            │                       │ debounce set │
                            │                       └──────┬───────┘
                            │                              ▼ Analyze(asset)
                            │             ┌─────────────────────────────┐   tool calls  ┌──────────────┐
                            │             │   Optimizer  (ReAct agent)   │──────────────▶│  Mistral API │
                            │             │  observe → reason → act loop │◀──────────────│ (func calls) │
                            │             └──────────────┬──────────────┘   tool results └──────────────┘
                            │                            ▼ propose_action
                            │             ┌─────────────────────────────┐  pass → Approved + dispatch
                            │             │ Validation gate (pure) +     │  fail → Pending + operator
                            │             │ Actuation service            │         + training datum
                            │             └─────────────────────────────┘
                            └──────────────────────────────────────────────────────────────────┘
   Postgres also stores: assets, action_commands, validation_models, training_data.
```

**Why Kafka-as-log (vs. an outbox):**

| | Kafka as event log *(chosen)* | Postgres outbox + Debezium CDC |
|---|---|---|
| Writes on ingest | 1 (produce) | 1 tx (events + outbox), then CDC relay |
| Dual-write risk | none | none (outbox is transactional) |
| Replay | offset reset to earliest | re-read DB / re-emit |
| Throughput ceiling | Kafka (very high) | Postgres write throughput |
| When to prefer | Kafka is the backbone; high fan-in | Postgres must also be a synchronous source of truth |

We choose Kafka-as-log. The alternative is documented for the case where Postgres
must remain the synchronous record.

---

## 3. Topics & partitioning

| Topic | Key | Partitions | Purpose |
|-------|-----|-----------|---------|
| `telemetry.events` | `asset_id` | N (e.g. 12) | the event log / source of truth (write path) |
| `action.commands` *(optional)* | `asset_id` | N | audit stream of proposed/approved actuation |
| `telemetry.events.dlq` | — | 1 | poison messages a consumer can't decode |

**Keying by `asset_id`** puts all of one asset's events on a single partition →
**ordering per asset**, which the last-value projection depends on. Different assets
spread across partitions → **parallelism**. A consumer group scales the projector up
to **partition count** (one consumer per partition max).

---

## 4. Services / bounded contexts

Each context owns its data and exposes narrow interfaces; dependencies point inward
(**DIP**) so infra and the LLM are swappable.

| Context | Responsibility | Talks to |
|---------|----------------|----------|
| `ingest` | HTTP → validate → **produce** to Kafka (keyed, batched) → 202 | Kafka producer |
| `projector` | **consume** group → idempotent last-value fold → upsert twin (Postgres) → **DEL Redis** → breach? → `Coalescer.Flag` | Kafka, Postgres, Redis |
| `twin` (read) | `GET /twin` cache-aside (Redis → Postgres → backfill) | Redis, Postgres |
| `validation` | **pure** `Decide(rules, proposal, state)`; per-asset → type limit lookup | (none — pure) |
| `actuation` | persist `ActionCommand`; pass → dispatch, fail → operator + training datum | Postgres, validation, twin |
| `optimizer` | **ReAct loop** over `LLMClient`; four dedicated tools | Mistral, twin, validation, actuation |
| `analysis` | `Coalescer` (per-asset debounce + worker pool) + `Sweep` (periodic) | optimizer |
| `platform` | Kafka/Postgres/Redis clients, config, migrations, metrics | infra |

---

## 5. Data stores

**Kafka** — the write-path log (`telemetry.events`). Retention long enough to replay;
tiered/compacted retention is deferred.

**PostgreSQL** — durable state and relational records:

| Table | Role |
|-------|------|
| `digital_twin_state` | derived read model, 1:1 with asset, `metrics` JSONB (`{metric: {v, ts}}`) for idempotent timestamp-guarded last-value |
| `assets` | the core registry (type, location, metadata) |
| `action_commands` | actuation log (Pending/Approved/Rejected) — itself event-sourced actuation |
| `validation_models` | physics safe-limits, per-asset **or** per-asset-type (`asset_id` → type fallback) |
| `training_data` | proposals the gate rejected, captured for later few-shot / fine-tuning |

**Redis** — hot cache of `DigitalTwinState`, keyed `twin:{asset_id}`. **Cache-aside**:
the projector only **invalidates** (`DEL`) on update; the reader backfills on miss.
This keeps the projector independent of Redis and avoids stale reads.

---

## 6. Scaling characteristics

- **Ingest** is bounded by Kafka, which absorbs the firehose; `POST` returns `202`
  the moment the produce is acked (write latency ≠ projection latency).
- **Projection** scales horizontally by adding consumers (≤ partition count) or
  raising partition count. The backpressure signal is **consumer lag**.
- **The AI is gated by the coalescer**, not the event rate: LLM calls track the
  number of *distinct anomalous assets*, independent of ingest throughput
  (see [llm-react.md](llm-react.md) and [testing.md](testing.md) §7).

---

## 7. SOLID / DRY (the parts that matter here)

- **SRP** — ingest, projection, validation, actuation, optimization are separate
  contexts with one reason to change each. The projector doesn't know HTTP exists;
  the API doesn't know how state is derived.
- **OCP** — a new `metric_type` or `target_state` is a new enum value + a handler
  registered in a map, not edits to a switch scattered across the code.
- **ISP / LSP** — consumers depend on narrow interfaces (`Producer`, `Consumer`,
  `TwinReader`, `LLMClient`, `OperatorNotifier`), never a fat "store".
- **DIP** — domain packages define the interfaces; `platform` provides the
  Kafka/Postgres/Redis implementations. This is what makes the transport, cache, and
  LLM swappable, and the whole system unit-testable with fakes.
- **DRY** — one canonical event struct + one (de)serialization path shared by produce
  and project; one migrations source; enums defined once. The read model is
  *derived*, never hand-maintained in parallel — no duplicated truth.
