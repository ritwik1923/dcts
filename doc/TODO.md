# Project Status Tracker — DCTS

---

## Phase 1 — Foundation (Postgres-backed Digital Twin)

### 1.1 Project scaffold & platform
- [ ] Initialize Go module and directory layout (per TRD §6)
- [ ] `internal/platform/` — Postgres client + config loader
- [ ] Database migration: all 7 tables (assets, events, digital_twin_state,
      projector_cursor, action_commands, physics_models, training_data)
- [ ] Seed 5 assets + type-fallback physics_models
- [ ] `GET /health` endpoint

### 1.2 Telemetry ingest
- [ ] `POST /assets/{id}/telemetry` handler
- [ ] metric_type enum validation + asset FK check
- [ ] Append to `events`; return `202 Accepted` with sequence_id
- [ ] 400 / 404 error responses

### 1.3 Cursor-tail projector
- [ ] Projector poll loop (200 ms cadence)
- [ ] Timestamp-guarded last-value fold → upsert `digital_twin_state`
- [ ] Cursor advance + persist
- [ ] `window_full` / `is_dirty` flag management
- [ ] `POST /debug/replay` (reset cursor + truncate twin state)
- [ ] `GET /debug/projector_cursor` (lag monitoring)

### 1.4 Twin read API
- [ ] `GET /assets/{id}/twin` (with optional include_history, include_last_analysis)
- [ ] `GET /twins` (dashboard snapshot, optional only_dirty filter)

### 1.5 Physics simulator
- [ ] `PhysicsSimulator` interface defined
- [ ] In-process deterministic forward model (5-min projection)
- [ ] Constraint checks: T_max, T_min, humidity, power, vibration, airflow
- [ ] Returns pass/fail, confidence, predicted_state, constraint_violations
- [ ] Unit tests: all constraint boundaries

### 1.6 LLM optimizer (ReAct loop)
- [ ] `LLMClient` interface + Mistral HTTP adapter
- [ ] `FakeLLMClient` for unit testing (scripts deterministic tool-call sequences)
- [ ] Bounded ReAct loop (max 3 turns, 30 s LLM timeout)
- [ ] Tool handlers: `get_asset_state`, `propose_action`,
      `run_physics_simulation`, `get_analytics`
- [ ] Tool JSON schemas snapshot-tested (contract tests)
- [ ] Unit tests: approve path, reject path, timeout, malformed args

### 1.7 Analysis scheduler & actuation
- [ ] `AnalysisScheduler` — per-asset dirty set + worker pool (size = #assets)
- [ ] Coalescing logic (one in-flight cycle per asset)
- [ ] `internal/actuation/` — persist ActionCommand, dispatch stub, Escalate
- [ ] `training_data` insert on physics gate rejection

### 1.8 Operator review API
- [ ] `GET /action_commands` (filter by status/asset, paginated)
- [ ] `POST /action_commands/{id}/approve`
- [ ] `POST /action_commands/{id}/reject`
- [ ] `GET /assets/{id}/analyses` (history, paginated)

### 1.9 React frontend
- [ ] Asset grid dashboard (5 asset cards, live metrics)
- [ ] Analysis detail panel (cycle steps, tool call log, verdict badge)
- [ ] Operator review queue (table + approve/reject)
- [ ] Projector health bar (bottom sticky)

### 1.10 Testing (Phase 1)
- [ ] L0 static: `go vet`, `golangci-lint`, migration/SQL lint
- [ ] L1 unit: validation.Decide, projector fold idempotency, coalescer debounce,
      ReAct loop (FakeLLMClient), Mistral mapping (httptest)
- [ ] L2 integration: testcontainers — write→read path, rebuild proof, at-least-once
- [ ] L3 contract: event schema forward-compat, tool schema snapshot
- [ ] System test: `cmd/loadgen -rate=25 -assets=5 -duration=300s`
- [ ] SLO assertions: ingest p99 < 50 ms, projector lag < 100 ms,
      analysis cycle ≤ 50 s, ≥6 analyses/min

---

## Phase 2 — Scale-Out (Kafka + Redis)

- [ ] Kafka producer in `internal/platform/kafka/`
- [ ] Kafka consumer group projector (swap `EventStream` adapter)
- [ ] DLQ topic (`telemetry.events.dlq`) for poison messages
- [ ] Redis client + cache-aside in `internal/twin/` (swap `TwinReader`)
- [ ] Projector: `DEL twin:{asset_id}` on upsert (invalidate only)
- [ ] Distributed `AnalysisQueue` (swap adapter)
- [ ] Horizontal projector scaling (consumer group per partition)
- [ ] Auth: JWT/API key middleware
- [ ] Per-asset ingest rate limiting (token bucket)
- [ ] L4 load test: `cmd/loadgen -rate=1000 -assets=200 -anomaly=0.02 -duration=60s`
- [ ] SLO: ingest p99 < 50 ms, consumer lag bounded, `llm_calls ≪ events_ingested`

---

## Phase 3 — Observability, Resilience & Fine-Tuning

- [ ] Prometheus metrics: events_ingested_total, llm_calls_total, consumer_lag,
      analysis_cycle_duration_seconds, gate_pass_total, gate_fail_total
- [ ] `GET /stats` JSON endpoint
- [ ] OpenTelemetry trace spans (ingest → projector → analysis → gate)
- [ ] Mistral retry with exponential backoff
- [ ] Redis-down graceful degradation (fallback to Postgres)
- [ ] Chaos tests (L5): broker restart, Mistral 5xx, Redis down, projector crash
- [ ] `training_data` batch export + Mistral fine-tuning pipeline
- [ ] Multi-region Postgres replication + Kafka MirrorMaker 2
