# Technical Requirement Document (TRD) — DCTS

## 1. Tech Stack

### Backend (Go)

| Concern | Choice | Notes |
| --- | --- | --- |
| Language | **Go** | Single binary, low latency, easy concurrency |
| Database | **PostgreSQL** (Phase 1) | Source of truth for events + read model |
| Event transport | **Postgres cursor-tail** (Phase 1) → **Kafka** (Phase 2) | Interface-seamed via `EventStream` |
| Read cache | **none** (Phase 1) → **Redis** (Phase 2) | Interface-seamed via `TwinReader` |
| LLM provider | **Mistral** (`mistral-large-latest`) | Behind `LLMClient` interface; swappable |
| Physics simulator | In-process deterministic model | Behind `PhysicsSimulator` interface |

### Frontend (React)

- **React** (TypeScript) — real-time ReAct loop visualization.
- Polls `GET /assets/{id}/twin?include_last_analysis=true`.
- Displays per-asset analysis cycle: Observe / Reason / Act / Verdict states.

## 2. Architecture Pattern

- **CQRS** — write path appends immutable events; read path is the derived twin.
- **Event Sourcing** — `events` table is source of truth; replay = reset cursor.
- **Physics-gated AI** — LLM proposes; deterministic simulator validates; only approved actions dispatch.

## 3. Interface Seams (Phase 1 → Phase 2)

| Seam | Phase 1 | Phase 2 |
| --- | --- | --- |
| `EventStream` | Postgres cursor-tail | Kafka producer + consumer group |
| `AnalysisQueue` | In-process dirty set + `sync.Map` | Distributed queue (Redis/Kafka) |
| `TwinReader` | Postgres direct query | Redis cache-aside over Postgres |
| `PhysicsSimulator` | In-process deterministic model | Same interface (or external service) |
| `LLMClient` | Mistral adapter | Any provider (swap one struct) |

## 4. Performance Targets (Phase 1)

- Ingest: **\~25 rps** across 5 assets (5 rps / asset); handle bursts up to 2× without data loss.
- Projector: poll every **200 ms**; process batch of 1000 rows per tick.
- Analysis cycle: **≤50 s** per asset (30 s LLM + 20 s physics sim).
- Worker pool: default size = number of assets (all assets analyzed in parallel).
- LLM calls: **\~6 / min** total (far below Mistral API limits).

## 5. Configuration (environment)

```
MISTRAL_API_KEY=...
MISTRAL_MODEL=mistral-large-latest
DATABASE_URL=postgres://...
PROJECTOR_POLL_MS=200
WORKER_POOL_SIZE=5     # = number of assets
REACT_MAX_TURNS=3
PHYSICS_SIM_TIMEOUT_S=20
LLM_TIMEOUT_S=30
```

## 6. Go Package Layout

```
cmd/
  server/       — HTTP server entrypoint
  loadgen/      — load generator (25 rps × 300 s test)
  replay/       — CLI to reset and replay event log
internal/
  ingest/       — POST /assets/{id}/telemetry handler
  projector/    — cursor-tail loop + idempotent fold
  twin/         — GET /twin handler
  analysis/     — AnalysisScheduler (coalesce + worker pool)
  optimizer/    — ReAct loop (LLMClient + tool dispatch)
  physics/      — PhysicsSimulator (deterministic gate)
  actuation/    — ActionCommand persistence + dispatch
  validation/   — pure Decide(rules, proposal, state) function
  platform/     — Postgres / Redis / Kafka clients, config, metrics
utils/
  schema/       — shared event structs + (de)serialization
```

## 7. Coding rule

- No file should be more than 400 lines of code
- Should follow google lints
- DRY & Solid principle should be followed