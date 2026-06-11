# DCTS — Data-Centre Twin & Scheduler

DCTS is a digital-twin control plane for a data centre. It ingests live telemetry from
servers and their supply equipment (water pumps, power-distribution units), keeps a
real-time model of each asset, and lets an AI agent **orchestrate the physical resource
graph** — bringing backup cooling/power online under load, pruning it when idle, and
failing over degraded equipment — with a deterministic safety gate validating every
action before it takes effect.

Everything runs as a **single Go binary** that serves both the REST API and an embedded
React dashboard. The only external dependency is PostgreSQL.

---

## How it works

```
 telemetry (HTTP)              ┌──────────────┐
   POST /telemetry  ──────────▶│  events log  │  append-only source of truth
                               └──────┬───────┘
                                      │  projector folds events
                                      ▼
                               ┌──────────────┐
                               │ digital twin │  current metrics per asset
                               └──────┬───────┘
                          window full │ (enough new points)
                                      ▼
                               ┌──────────────┐   propose    ┌────────────┐
                               │  optimizer   │ ───────────▶ │  AI agent  │
                               │ (Observe →   │ ◀─────────── │ (built-in  │
                               │  Reason →    │   action     │ or Mistral)│
                               │  Act)        │              └────────────┘
                               └──────┬───────┘
                                      │ validate
                                      ▼
                               ┌──────────────┐  pass → apply + dispatch
                               │ physics gate │  fail → hold for operator review
                               └──────────────┘
```

**Event-sourced core.** Telemetry is appended to an immutable `events` log. A projector
folds those events into each asset's current state (the "digital twin"). Because state is
derived, it can be rebuilt from the log at any time.

**The resource graph.** A server is connected to the equipment that supplies it — water
pumps over *coolant* edges and PDUs over *power* edges. Each connection can be **active**
(serving) or a **standby backup**. Nodes are colour-coded by health (green / amber / red).

**AI orchestration.** When an asset accumulates enough new telemetry, the optimizer runs
an Observe → Reason → Act cycle. The AI agent proposes one action; a deterministic physics
gate simulates it and only safe actions are applied. The agent can:

- **connect / disconnect resources** — add a backup pump or PDU when a server nears its
  thermal or power limit, and shed redundant ones when load subsides (to save energy);
- **fail over degraded equipment** — when a pump's outlet flow or a PDU's power delivery
  collapses, bring a backup online, take the failing unit **out of service**, and raise a
  **maintenance** request for an operator;
- **alert** operators when something needs attention and can't be auto-mitigated.

Actions that pass the gate are applied automatically; anything needing a human (e.g.
maintenance) is held as **Pending** for one-click approve/reject in the dashboard.

---

## Tech stack

- **Backend:** Go · `net/http` · `pgx/v5` · PostgreSQL · event sourcing + CQRS
- **Frontend:** React · TypeScript · Vite · Tailwind · Recharts (embedded in the binary)
- **AI:** a deterministic built-in engine (no API key needed) or **Mistral**, swappable
  by configuration

## Project layout

```
cmd/dcts/        entry point — wires everything together and starts the server
internal/
  domain/        core types and the swappable interfaces (AI agent, physics gate)
  store/         all SQL — the events log, twin state, and resource graph
  projector/     folds the events log into twin state
  scheduler/     decides which assets to analyse, with a bounded worker pool
  optimizer/     the Observe → Reason → Act analysis cycle
  llm/           the AI agent: built-in engine + Mistral, behind one interface
  physics/       the deterministic safety gate
  api/           REST handlers + serves the embedded dashboard
web/             React dashboard source (built into the binary)
```

---

## Getting started

### Prerequisites

- **Go** 1.26+
- **Node** 20+
- **PostgreSQL** (a local instance, or Docker)

### Run locally

```bash
# 1. Start PostgreSQL (or point DATABASE_URL at your own instance)
docker compose up -d postgres
export DATABASE_URL="postgres://dcts:dcts@localhost:5432/dcts?sslmode=disable"

# 2. Build the dashboard + backend and run (the UI is embedded in the binary)
make build
make run                      # → http://localhost:8080

# 3. Open the dashboard
open http://localhost:8080
```

The database schema is created automatically on first start — no migration step.

### Frontend development (hot reload)

```bash
make run        # backend on :8080 (in one terminal)
make web-dev    # Vite dev server on :5173, proxying /api to the backend
```

### Tests

```bash
go test ./...
go vet ./...
```

---

## Using the dashboard

1. **Add a server** from the top bar, then open it.
2. Switch to the **Orchestration** view and click **Configure topology** → *Quick demo
   setup* to create water pumps and PDUs and wire them to the server (or map your own).
3. Drive the simulation from a server's detail page:
   - **Low / Mid / High** stream a workload level — push **High** and watch the AI bring a
     backup pump/PDU online; drop to **Low** and watch it prune the redundant ones.
   - **Degrade** injects a fault into the asset you're viewing. Degrade a pump or PDU and
     its connected server reacts — failing over to a backup, taking the bad unit out of
     service, and scheduling maintenance.
4. The **AI Orchestration Feed** and the animated graph show each decision live; **Pending**
   actions (like maintenance) can be approved or rejected inline.

---

## Configuration

All settings are environment variables (a local `.env` file is also read).

| Variable | Default | Description |
|----------|---------|-------------|
| `DATABASE_URL` | `postgres://dcts:dcts@localhost:5432/dcts` | PostgreSQL connection string |
| `HTTP_ADDR` | `:8080` | address the server listens on |
| `LLM_PROVIDER` | `fake` | AI engine: `fake` (built-in, offline) or `mistral` |
| `MISTRAL_API_KEY` | — | required when `LLM_PROVIDER=mistral` |
| `WINDOW_SIZE` | `30` | new telemetry points per asset before an analysis runs |
| `WORKER_POOL_SIZE` | `0` (= asset count) | concurrent analyses |

Without a Mistral key the built-in engine runs everything deterministically, so the whole
system works offline.

---

## Deployment

A multi-stage [Dockerfile](Dockerfile) builds the dashboard, embeds it in the Go binary,
and produces a small runtime image. See **[DEPLOY-fly.md](DEPLOY-fly.md)** for a complete
guide to deploying on Fly.io (the image runs on any container host + managed PostgreSQL).
