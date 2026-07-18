# DCTS — Phase-wise Testing Plan

> Digital Control Twin System — Testing strategy across all project phases.

---

## Test Levels Overview

| Level | Name | Scope | Tools | Runs In |
| --- | --- | --- | --- | --- |
| L0 | Static | Lint, vet, SQL schema validation | `go vet`, `golangci-lint` | CI (every PR) |
| L1 | Unit | Pure functions, mocked interfaces | Go `testing`, `FakeLLMClient` | CI (every PR) |
| L2 | Integration | Multi-component with real Postgres | `testcontainers-go` (Postgres) | CI (merge) |
| L3 | Contract | Schema compatibility, API snapshots | Go snapshot tests | CI (every PR) |
| L4 | System / Load | End-to-end throughput, SLO validation | `cmd/loadgen` | Pre-release |
| L5 | Chaos | Fault injection, resilience | Custom harness | Pre-release |

---

## Phase 1 — Foundation (Postgres-backed Digital Twin)

### L0 — Static Analysis

- [ ] `go vet ./...` passes with zero warnings

- [ ] `golangci-lint run` passes (config: `.golangci.yml`)

- [ ] SQL migration files lint (valid syntax for all 7 tables: `assets`, `events`, `digital_twin_state`, `projector_cursor`, `action_commands`, `physics_models`, `training_data`)

### L1 — Unit Tests

#### 1.1 Project Scaffold & Platform (`internal/config`, `internal/store`)

- [ ] Config loader reads all env vars (`DATABASE_URL`, `MISTRAL_API_KEY`, `PROJECTOR_POLL_MS`, etc.)

- [ ] Config defaults are applied when env vars are missing

- [ ] Postgres client initializes connection pool correctly

#### 1.2 Telemetry Ingest (`internal/api`)

- [ ] `POST /assets/{id}/telemetry` — valid payload returns `202 Accepted` with `sequence_id`

- [ ] Invalid `metric_type` returns `400 Bad Request`

- [ ] Non-existent `asset_id` returns `404 Not Found`

- [ ] Missing required fields returns `400`

#### 1.3 Cursor-tail Projector (`internal/projector`)

- [ ] Timestamp-guarded fold: newer event updates value

- [ ] Timestamp-guarded fold: older event does **not** overwrite newer value (idempotency proof)

- [ ] Cursor advances after successful batch processing

- [ ] `window_full` flag set when 30-point telemetry window fills

- [ ] `is_dirty` flag toggled correctly on new events

- [ ] Empty batch (no new events) is a no-op — cursor unchanged

#### 1.4 Twin Read API (`internal/api`)

- [ ] `GET /assets/{id}/twin` returns current twin state

- [ ] `?include_history=true` appends metric history

- [ ] `?include_last_analysis=true` appends last analysis result

- [ ] `GET /twins` returns all 5 asset snapshots

- [ ] `?only_dirty=true` filters correctly

#### 1.5 Physics Simulator (`internal/physics`)

- [ ] Forward model produces deterministic output for fixed input

- [ ] Constraint check: `T > T_max` → `pass: false`

- [ ] Constraint check: `T < T_min` → `pass: false`

- [ ] Humidity, power, vibration, airflow boundary checks

- [ ] Result includes `confidence`, `predicted_state`, `constraint_violations`

- [ ] Division-by-zero protection: denominator clamped to minimum

- [ ] Timeout: simulation respects `PHYSICS_SIM_TIMEOUT_S`; returns error on timeout

#### 1.6 LLM Optimizer — ReAct Loop (`internal/optimizer`, `internal/llm`)

- [ ] Happy path: `FakeLLMClient` → `get_asset_state` → `propose_action` → physics passes → `ActionCommand{status: Approved}`

- [ ] Reject path: physics fails → LLM re-reasons → exhausts turns → `ActionCommand{status: Pending}`

- [ ] Timeout: LLM call exceeds `LLM_TIMEOUT_S` → graceful error

- [ ] Malformed tool-call arguments → error returned as Observation (not crash)

- [ ] ReAct loop bounded to `REACT_MAX_TURNS`

- [ ] Mistral adapter: request/response mapping is correct (JSON schema, tool definitions)

#### 1.7 Analysis Scheduler & Actuation (`internal/scheduler`)

- [ ] Dirty asset enqueued into worker pool

- [ ] Coalescing: duplicate enqueue for same asset within in-flight cycle is a no-op

- [ ] `ActionCommand` persisted with correct status (`Approved` / `Pending`)

- [ ] `training_data` row inserted on physics gate rejection

#### 1.8 Operator Review API (`internal/api`)

- [ ] `GET /action_commands?status=Pending` returns only pending items

- [ ] `POST /action_commands/{id}/approve` transitions status to `Approved`

- [ ] `POST /action_commands/{id}/reject` transitions status to `Rejected`, stores reason

- [ ] `GET /assets/{id}/analyses` returns paginated analysis history

#### 1.9 React Frontend (`web/`)

- [ ] Asset grid renders 5 cards with live metric badges

- [ ] Analysis detail panel shows cycle steps (Observe → Reason → Act → Verdict)

- [ ] Operator review queue table loads pending actions

- [ ] Approve/reject buttons call correct API endpoints

- [ ] Projector health bar reflects current lag

### L2 — Integration Tests (testcontainers — Postgres)

- [ ] **Write → Read path**: Ingest telemetry → projector processes → `GET /twin` returns correct values

- [ ] **Rebuild proof**: Replay all events from `event_id: 0` → twin state is byte-identical to pre-replay

- [ ] **At-least-once guarantee**: Simulated projector crash mid-batch → restart → no data loss, cursor resumes correctly

- [ ] **Full cycle**: Ingest → projector → scheduler → optimizer (FakeLLM) → physics gate → ActionCommand persisted

- [ ] **Replay endpoint**: `POST /debug/replay` resets cursor, truncates twin state, re-folds events

### L3 — Contract Tests

- [ ] Event schema forward-compatibility: adding a new field does not break existing deserialization

- [ ] Tool JSON schema snapshots for all 4 tools match committed snapshots:

  - `get_asset_state`
  - `propose_action`
  - `run_physics_simulation`
  - `get_analytics`

- [ ] API response schemas: `GET /twin`, `GET /action_commands` match OpenAPI spec

### L4 — System / Load Test

- [ ] `cmd/loadgen -rate=25 -assets=5 -duration=300s` completes successfully

- [ ] Ingest p99 latency `< 50 ms`

- [ ] Projector lag `< 100 ms`

- [ ] Analysis cycle per asset `≤ 50 s`

- [ ] Analyses/min (5 assets) `≥ 6 total`

- [ ] Error rate: `0` 5xx responses

- [ ] No goroutine leaks after load test completes

---

## Phase 2 — Scale-Out (Kafka + Redis)

### L0 — Static Analysis

- [ ] `go vet ./...` passes with new Kafka/Redis packages

- [ ] `golangci-lint run` — no new warnings from adapter code

### L1 — Unit Tests

#### Kafka Adapter (`internal/store/kafka`)

- [ ] Kafka producer serializes event correctly

- [ ] Kafka consumer deserializes event correctly

- [ ] Consumer group offset commit on successful processing

- [ ] DLQ routing for poison/malformed messages (`telemetry.events.dlq`)

#### Redis Adapter (`internal/store/redis`)

- [ ] Cache-aside: cache miss → Postgres read → cache populated

- [ ] Cache-aside: cache hit → returns cached value (no Postgres call)

- [ ] Projector invalidates cache: `DEL twin:{asset_id}` on upsert

- [ ] TTL expiration works as expected

#### Auth Middleware

- [ ] Valid JWT/API key → request passes through

- [ ] Missing/invalid token → `401 Unauthorized`

- [ ] Expired token → `401 Unauthorized`

#### Rate Limiting

- [ ] Per-asset token bucket: within limit → `202 Accepted`

- [ ] Per-asset token bucket: exceeded → `429 Too Many Requests`

- [ ] Rate limit resets after window expiry

### L2 — Integration Tests (testcontainers — Postgres + Redpanda + Redis)

- [ ] **Kafka write → read path**: Produce event → consumer processes → twin state updated

- [ ] **Adapter swap verification**: Same test suite from Phase 1 L2 passes with Kafka `EventStream` adapter

- [ ] **Adapter swap verification**: Same test suite from Phase 1 L2 passes with Redis `TwinReader` adapter

- [ ] **DLQ**: Inject malformed event → consumed, routed to DLQ topic, not crash

- [ ] **Distributed AnalysisQueue**: Multiple workers dequeue without duplicate processing

- [ ] **Consumer group rebalance**: Kill one consumer → remaining consumers pick up partitions

### L3 — Contract Tests

- [ ] Kafka message schema matches event schema (backward-compatible Avro/JSON)

- [ ] Redis cache value schema matches `DigitalTwinState` struct

- [ ] All Phase 1 L3 contract tests still pass

### L4 — Load Test (scaled)

- [ ] `cmd/loadgen -rate=1000 -assets=200 -duration=300s` completes

- [ ] Ingest p99 latency `< 50 ms` at 1000 rps

- [ ] Projector lag `< 100 ms` with Kafka transport

- [ ] Redis cache hit ratio `> 90%` under steady-state reads

- [ ] No consumer lag growth over 5-minute sustained load

- [ ] Horizontal scaling: 3 projector instances handle partitioned load evenly

---

## Phase 3 — Observability, Resilience & Fine-Tuning

### L0 — Static Analysis

- [ ] `go vet ./...` passes with OpenTelemetry and Prometheus imports

- [ ] `golangci-lint run` — no new warnings

### L1 — Unit Tests

#### Prometheus Metrics

- [ ] `events_ingested_total` counter increments on each ingest

- [ ] `llm_calls_total` counter increments per LLM invocation

- [ ] `analysis_cycle_duration_seconds` histogram records cycle time

- [ ] `gate_pass_total` / `gate_fail_total` counters track physics gate decisions

- [ ] `consumer_lag` gauge reflects current consumer group lag

#### Observability Endpoints

- [ ] `GET /stats` returns JSON with current metric snapshot

- [ ] `GET /metrics` returns valid Prometheus exposition format

#### Retry Logic

- [ ] Mistral retry: transient 5xx → exponential backoff → successful retry

- [ ] Mistral retry: persistent failure → gives up after max retries → error returned

- [ ] Backoff intervals follow configured jitter and cap

#### Graceful Degradation

- [ ] Redis down → `TwinReader` falls back to Postgres direct query

- [ ] Redis recovery → `TwinReader` resumes using cache

- [ ] Degradation event logged and metric emitted

### L2 — Integration Tests

- [ ] **Trace spans**: Ingest → projector → analysis → gate produces complete distributed trace

- [ ] **Metrics scrape**: Prometheus scrape endpoint returns expected counters after test traffic

- [ ] **Redis failover**: Kill Redis container → system continues serving from Postgres → restart Redis → cache resumes

### L3 — Contract Tests

- [ ] All Phase 1 and Phase 2 L3 tests still pass

- [ ] `GET /stats` response schema matches documented format

- [ ] Prometheus metric names and labels match the documented set

### L5 — Chaos Tests

- [ ] **Kafka broker restart**: Broker goes down for 30s → producer buffers → broker recovers → no event loss

- [ ] **Mistral 5xx storm**: LLM returns 500 for 60s → retry with backoff → recovers gracefully → pending escalations created

- [ ] **Redis down**: Cache unavailable → reads served from Postgres → latency increases but no errors

- [ ] **Projector crash mid-batch**: Kill projector process → restart → cursor resumes from last checkpoint → no duplicate twin updates

- [ ] **Full failover drill**: All external dependencies fail simultaneously → system degrades gracefully, no panics, audit log intact

### Fine-Tuning Pipeline

- [ ] `training_data` batch export produces valid JSONL

- [ ] Exported data matches expected schema for Mistral fine-tuning

- [ ] Fine-tuned model can be hot-swapped via `LLMClient` interface without restart

---

## Test Execution Commands

```bash
# L0 — Static Analysis
go vet ./...
golangci-lint run

# L1 — Unit Tests
go test ./internal/... -v -count=1

# L2 — Integration Tests (requires Docker)
go test ./internal/... -tags=integration -v -count=1

# L3 — Contract Tests
go test ./internal/... -tags=contract -v -count=1 -update-snapshots=false

# L4 — Load Test (Phase 1)
go run ./cmd/loadgen -rate=25 -assets=5 -duration=300s

# L4 — Load Test (Phase 2)
go run ./cmd/loadgen -rate=1000 -assets=200 -duration=300s

# L5 — Chaos Tests (Phase 3)
go test ./internal/... -tags=chaos -v -timeout=600s
```

---

## SLO Validation Matrix

| Signal | Phase 1 Target | Phase 2 Target | Phase 3 Target |
| --- | --- | --- | --- |
| Ingest p99 latency | `< 50 ms` | `< 50 ms` | `< 50 ms` |
| Projector lag | `< 100 ms` | `< 100 ms` | `< 100 ms` |
| Analysis cycle (per asset) | `≤ 50 s` | `≤ 50 s` | `≤ 50 s` |
| Analyses/min (5 assets) | `≥ 6` | `≥ 6` | `≥ 6` |
| Error rate (5xx) | `0` | `0` | `0` |
| Cache hit ratio | N/A | `> 90%` | `> 90%` |
| Trace coverage | N/A | N/A | `100%` of flows |
