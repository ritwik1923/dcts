# DCTS — Phase 1 (Go)

A single-process digital twin for a small fleet of data-center assets. Telemetry is
appended to an immutable Postgres **events** log (write path); an in-process
**projector** folds it into `digital_twin_state` (read path); a **ReAct optimizer**
proposes control actions and a deterministic **physics gate** validates every proposal
before dispatch.

> **No Kafka, no Redis** — that's [Phase 2](docs/architecture.md). The swap points
> (`LLMClient`, `Simulator`, the event stream) are Go interfaces, so Phase 2 is an
> adapter swap, not a rewrite. Design docs: [docs/phase1/](docs/phase1/).

## Stack

Go 1.26 · PostgreSQL · `net/http` (stdlib router) · `pgx/v5` · CQRS + Event Sourcing ·
React + TypeScript + Vite + Tailwind dashboard (embedded in the binary).

## Layout

```
cmd/dcts/            composition root: wires seams, starts HTTP + projector + scheduler
internal/
  config/            env-driven settings (fleet/workers/timing are config, not code)
  domain/            core types + seam interfaces (LLMClient, Simulator) — depends on nothing
  store/             the only SQL; CQRS write/read split; transactional fold (shared, DRY)
  physics/           deterministic gate — implements domain.Simulator
  llm/               reasoning seam — Fake (offline) + real Mistral ReAct behind domain.LLMClient
  projector/         tails events, folds into the twin (Kafka-consumer stand-in)
  scheduler/         per-asset coalescing + bounded worker pool
  optimizer/         the ReAct cycle: Observe → Reason → Act(gate) → Observe
  api/               thin REST handlers + embedded SPA serving (docs/phase1/api.md)
  web/               go:embed of the built dashboard (internal/web/dist)
web/                 React + TS dashboard source (Vite); builds into internal/web/dist
test_tools/          Python load generator (25 rps × N s)
```

## Run

```bash
# 1. Postgres (any instance works; point DATABASE_URL at it)
docker compose up -d postgres            # if docker is available, OR use a local cluster

export DATABASE_URL="postgres://dcts:dcts@localhost:5432/dcts?sslmode=disable"

# 2. Build the dashboard + backend, then run (UI is embedded in the binary)
make build                               # npm build -> internal/web/dist, then go build
make run-phase1                          # -> http://localhost:8080  (dashboard + API)

# 3. Drive it
make smoke                               # test_tools load generator, 25 rps
```

`go test ./...` and `go vet ./...` for checks. For frontend hot-reload during
development: `make web-dev` (Vite on :5173, proxies `/api` to the backend on :8080).

## Dashboard

A single-binary React UI is served at `/` and talks to the API under `/api`:

- **Dashboard** — server cards with green/amber/red status from current metrics vs. limits
- **Detail view** — live metric charts (Recharts), constraint progress bars, and the
  LLM action history with one-click **Approve / Reject** for `Pending` commands
- **Add Server** modal, **Delete Server**, and a **Send Test Telemetry** button (demo)

Real-time updates use polling (3–5 s); WebSocket streaming is the Phase 2 upgrade.

## Key configuration (env)

| Var | Default | Meaning |
|-----|---------|---------|
| `DATABASE_URL` | `postgres://dcts:dcts@localhost:5432/dcts` | Postgres DSN |
| `WINDOW_SIZE` | `30` | points per asset before an analysis triggers |
| `WORKER_POOL_SIZE` | `0` (= #assets) | analysis concurrency |
| `LLM_PROVIDER` | `fake` | `fake` (offline) or `mistral` |
| `LLM_LATENCY_MS` / `SIM_LATENCY_MS` | `0` | emulate the ~30s LLM / ~20s gate budget |

## What's verified working

Ingest → projector fold (idempotent, timestamp-guarded) → twin · window → scheduler →
optimizer → physics gate · gate **pass** → Approved + dispatched · gate **fail** →
Pending + operator review + training datum · operator approve/reject · `/debug/replay`
rebuilds the twin from events identically (Event Sourcing) · standard error codes
(400/404/409).
