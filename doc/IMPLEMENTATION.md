# Implementation Phases — DCTS

## Phase 1 — Foundation: Postgres-backed Digital Twin (no Kafka, no Redis)

Goal: One process, one Postgres database, 5 assets × 5 sensors at \~25 rps. CQRS + Event Sourcing fully in place, with interface seams for Phase 2.

### 1.1 Project scaffold & platform

- Initialize Go module (`go mod init`).
- Set up `internal/platform/` — Postgres client, migrations runner, config loader (env vars per TRD §5).
- Write and run baseline migration: all 7 tables (see SCHEMA.md §1–7).
- Seed `assets` with 5 rows; seed `physics_models` with type-fallback defaults.
- Add `/health` endpoint verifying Postgres connectivity.

### 1.2 Telemetry ingest

- Implement `POST /assets/{id}/telemetry` handler in `internal/ingest/`.
- Validate `metric_type` (enum check), `asset_id` (FK lookup), `timestamp`.
- Append row to `events` table; return `202 Accepted` with `event_id + sequence_id`.
- Return `400` for invalid metric type; `404` for unknown asset.

### 1.3 Cursor-tail projector

- Implement the projector loop in `internal/projector/`:
  - Read `projector_cursor.last_processed_event_id`.
  - `SELECT id, asset_id, metric_type, value, event_timestamp FROM events WHERE id > :cursor ORDER BY id LIMIT 1000`.
  - For each row: timestamp-guarded last-value fold → upsert `digital_twin_state`.
  - Advance and persist cursor.
  - Poll every 200 ms; mark asset `window_full` when ≥30 new points folded.
- Implement `POST /debug/replay` (reset cursor to 0 + truncate twin state).

### 1.4 Twin read API

- Implement `GET /assets/{id}/twin` in `internal/twin/`.
- Optional query params: `include_history`, `include_last_analysis`.
- Implement `GET /twins` for dashboard snapshot (all assets).

### 1.5 Physics simulator

- Implement `internal/physics/` — deterministic forward model (≤20 s bound).
- Input: current twin state + proposed action (type, target_value).
- Output: `{pass, confidence, predicted_state, constraint_violations}`.
- Implement `PhysicsSimulator` interface so Phase 2 can swap to an external service.
- Unit test: every constraint boundary (T_max, power_max, humidity_max, vibration_threshold).

### 1.6 LLM optimizer (ReAct loop)

- Implement `LLMClient` interface + Mistral adapter (`internal/optimizer/`).
- Implement `FakeLLMClient` for unit tests — scripts deterministic tool-call sequences.
- Implement the bounded loop (max 3 turns, 30 s timeout):
  1. Build `msgs` with system prompt (role, safe-limit policy) + user prompt.
  2. Call `LLMClient.Chat(model, msgs, tools)`.
  3. For each `tool_call` in the response: dispatch to the correct tool handler.
  4. Append tool results as `role:"tool"` observations.
  5. Break on `finish_reason != "tool_calls"`.
- Wire four tool handlers: `get_asset_state`, `propose_action`, `run_physics_simulation`, `get_analytics`.

### 1.7 Analysis scheduler & actuation

- Implement `internal/analysis/` — `AnalysisScheduler` with per-asset dirty set + `sync.WaitGroup`-based worker pool (default size = #assets).
- Coalescing: if an asset is `in_flight`, new dirty signals update the dirty flag but do not re-queue; on cycle completion, check if dirty → re-queue immediately.
- Implement `internal/actuation/` — persist `ActionCommand`; on `pass` → dispatch (stub adapter); on `fail` → mark `Pending` + `OperatorNotifier.Escalate` + insert into `training_data`.

### 1.8 Operator review API

- `GET /action_commands` (filterable by status/asset, paginated).
- `POST /action_commands/{id}/approve`.
- `POST /action_commands/{id}/reject` (body: reason).
- `GET /assets/{id}/analyses` (history, paginated).

### 1.9 React frontend

- Initialize React (TypeScript) app in `web/`.
- Implement asset grid dashboard — card per asset with live metrics.
- Implement analysis detail panel — cycle steps, tool call log, verdict badge.
- Implement operator review queue — table, approve/reject actions.
- Add projector health bar (bottom sticky — polls `/debug/projector_cursor`).

---

## Phase 2 — Scale-Out: Kafka + Redis (adapter swap, no domain logic changes)

> **Goal:** Replace the Postgres cursor-tail with Kafka, add Redis cache-aside, and enable horizontal scaling — by swapping adapters behind the existing interfaces.

### 2.1 Kafka event transport

- Stand up Kafka cluster (or Redpanda for local dev).
- Implement Kafka `Producer` in `internal/platform/kafka/` — `ingest` writes directly to `telemetry.events` topic (key = `asset_id`); return `202` on Kafka ack.
- Implement Kafka `Consumer` group — replaces the Postgres cursor-tail projector.
- No change to the projector fold logic (idempotent last-value); change only the `EventStream` adapter.
- Add `telemetry.events.dlq` for poison messages.

### 2.2 Redis read cache

- Add Redis client to `internal/platform/redis/`.
- Implement cache-aside in `internal/twin/`:
  - Reader tries Redis first (`GET twin:{asset_id}`).
  - On miss: read from Postgres, backfill Redis.
  - Projector only `DEL twin:{asset_id}` on upsert (invalidate, never write-through).
- `TwinReader` interface already in place — swap implementation, no optimizer changes.

### 2.3 Distributed analysis queue

- Replace the in-process dirty set with a Redis Streams or Kafka-based task queue.
- `AnalysisQueue` interface already in place — swap implementation.
- Multiple `optimizer` service instances can now consume from the queue horizontally.

### 2.4 Consumer group horizontal scaling

- Increase Kafka partition count for `telemetry.events`.
- Deploy multiple projector consumer instances (one per partition max).
- Consumer lag becomes the primary backpressure signal.

### 2.5 Auth & rate limiting

- Add token-based auth (JWT or API key) to all HTTP endpoints.
- Add per-asset token-bucket rate limiter on ingest.
- Dashboard query quota.

### 2.6 Load testing & SLO validation (Phase 2 targets)

- `cmd/loadgen` at **1000 rps**, 200 assets, 2% anomaly injection.
- SLOs: ingest p99 &lt; 50 ms, consumer lag bounded, `llm_calls ≪ events_ingested`.

---

## Phase 3 — Observability, Resilience & Fine-Tuning

### 3.1 Metrics & tracing

- Expose Prometheus metrics: `events_ingested_total`, `llm_calls_total`, `consumer_lag`, `analysis_cycle_duration_seconds`, `gate_pass_total`, `gate_fail_total`.
- `GET /stats` returns key counters as JSON (L4 SLO assertions).
- OpenTelemetry trace spans for ingest → projector → analysis → gate.

### 3.2 Chaos & resilience hardening

- Implement Mistral retry with exponential backoff (3 retries before → `Pending`).
- Redis-down degradation: `TwinReader` falls back to Postgres reads automatically.
- Projector crash recovery: consumer resumes from committed Kafka offset on restart.
- Broker partition restart test: verify no data loss or duplicated effects.

### 3.3 LLM fine-tuning pipeline

- Batch export `training_data` (rejected proposals + states + reasons).
- Format as few-shot examples for Mistral fine-tuning API.
- Evaluate improved model on replay of historical rejected proposals.

### 3.4 Multi-region replication

- Postgres streaming replication standby.
- Kafka MirrorMaker 2 for cross-region topic mirroring.
- Disaster recovery runbook.