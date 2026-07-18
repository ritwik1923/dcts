# Product Requirement Document (PRD) — DCTS (Digital Control Twin System)

## 1. Problem Statement
Data-center operators need to continuously monitor hundreds of physical assets
(HVAC coolers, PDUs, servers, etc.) that emit high-frequency sensor telemetry. Manual
oversight cannot keep up. DCTS provides an autonomous digital-twin platform that:
- Ingests real-time telemetry at high throughput.
- Maintains a derived **DigitalTwinState** per asset (latest sensor snapshot).
- Runs a **physics-gated AI optimizer** that proposes and validates control actions
  without requiring human intervention for safe decisions.

## 2. Target Audience
- **Data-center SREs / operators**: receive escalations only when the physics gate
  rejects an AI proposal; approve or reject via the operator review UI.
- **Platform engineers**: maintain the ingest pipeline, projector, and analysis
  scheduler.
- **AI/ML engineers**: iterate on the LLM prompt, tool schemas, and physics model.

## 3. Core Features (MVP — Phase 1)
- **Telemetry ingest:** `POST /assets/{id}/telemetry` — accepts temperature, humidity,
  airflow, vibration, and power readings at ~25 rps across 5 assets.
- **DigitalTwinState:** Derived, per-asset projection of the latest value per metric
  stored in Postgres; queryable at `GET /assets/{id}/twin`.
- **ReAct AI optimizer:** A bounded Observe→Reason→Act loop using an LLM
  (Mistral) and four dedicated tools: `get_asset_state`, `propose_action`,
  `run_physics_simulation`, `get_analytics`.
- **Physics simulation gate:** Deterministic forward-model simulation (≤20 s) that
  validates every LLM proposal before actuation.
- **Operator review:** Rejected proposals surface in an operator queue; human approves
  or rejects with notes.
- **Replay / rebuild:** The event log is the source of truth; the twin can always be
  rebuilt by replaying all events (Event Sourcing guarantee).
- **React visualization:** A browser UI shows the live ReAct reasoning loop per asset.

## 4. Deferred to Phase 2
- Kafka event transport (replace Postgres cursor-tail projector).
- Redis read cache (cache-aside for `GET /twin`).
- Distributed worker queue (replace in-process dirty-set + thread pool).
- Consumer group horizontal scaling.
- Multi-region replication.

## 5. SLOs (Phase 1)
| Signal | Target |
|--------|--------|
| Ingest p99 latency | < 50 ms |
| Projector lag | < 100 ms |
| Analysis cycle (per asset) | ≤ 50 s |
| Analyses / min (5 assets) | ≥ 6 total |
| Error rate | 0 5xx |
