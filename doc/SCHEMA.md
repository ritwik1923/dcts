# Data Schema — DCTS (Phase 1, Postgres)

## 1. `assets` table
```sql
CREATE TABLE assets (
    asset_id    VARCHAR(64) PRIMARY KEY,          -- e.g. 'asset-001'
    type        VARCHAR(32) NOT NULL,             -- 'hvac-cooler', 'pdu', 'server'
    location    VARCHAR(128) NOT NULL,            -- 'row-a', 'rack-b7'
    metadata    JSONB,                            -- model, vendor, installed date
    enabled     BOOLEAN DEFAULT true,
    created_at  TIMESTAMPTZ DEFAULT NOW(),
    updated_at  TIMESTAMPTZ DEFAULT NOW()
);
```

## 2. `events` table (append-only; source of truth)
```sql
CREATE TABLE events (
    id               BIGSERIAL PRIMARY KEY,       -- cursor for projector
    asset_id         VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    metric_type      VARCHAR(32) NOT NULL,        -- temperature|humidity|airflow|vibration|power
    value            NUMERIC(10,2) NOT NULL,
    unit             VARCHAR(16),                 -- celsius|percent|m3/h|hz|kw
    event_timestamp  TIMESTAMPTZ NOT NULL,        -- sensor reading time
    created_at       TIMESTAMPTZ DEFAULT NOW()    -- DB arrival time
);
```

## 3. `digital_twin_state` table (derived read model)
```sql
CREATE TABLE digital_twin_state (
    asset_id        VARCHAR(64) PRIMARY KEY REFERENCES assets(asset_id),
    metrics         JSONB NOT NULL,
    -- { "temperature": {"v": 75.3, "ts": "2026-06-08T14:32:45Z"}, ... }
    last_updated    TIMESTAMPTZ NOT NULL,
    window_full     BOOLEAN DEFAULT false,
    is_dirty        BOOLEAN DEFAULT false,
    last_analysis_id VARCHAR(128),
    updated_at      TIMESTAMPTZ DEFAULT NOW()
);
```

## 4. `projector_cursor` table (singleton)
```sql
CREATE TABLE projector_cursor (
    id                      INTEGER PRIMARY KEY CHECK (id = 1),
    last_processed_event_id BIGINT NOT NULL DEFAULT 0,
    updated_at              TIMESTAMPTZ DEFAULT NOW()
);
INSERT INTO projector_cursor VALUES (1, 0) ON CONFLICT DO NOTHING;
```

## 5. `action_commands` table (actuation log)
```sql
CREATE TABLE action_commands (
    command_id      VARCHAR(64) PRIMARY KEY,
    asset_id        VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    analysis_id     VARCHAR(128),
    proposed_action JSONB NOT NULL,
    -- { "action_type": "set_airflow", "target_value": 8500, "rationale": "..." }
    physics_verdict JSONB,
    -- { "pass": true, "confidence": 0.92, "predicted_state": {...} }
    status          VARCHAR(32) NOT NULL,         -- Pending|Approved|Rejected|Dispatched
    rejection_reason VARCHAR(500),
    operator_notes  VARCHAR(500),
    created_at      TIMESTAMPTZ DEFAULT NOW(),
    approved_at     TIMESTAMPTZ,
    dispatched_at   TIMESTAMPTZ
);
```

## 6. `physics_models` table
```sql
CREATE TABLE physics_models (
    id                       BIGSERIAL PRIMARY KEY,
    asset_id                 VARCHAR(64) REFERENCES assets(asset_id),  -- NULL = type fallback
    asset_type               VARCHAR(32),
    temp_max_c               NUMERIC(5,1) DEFAULT 78,
    temp_min_c               NUMERIC(5,1) DEFAULT 10,
    humidity_max_pct         NUMERIC(5,1) DEFAULT 70,
    humidity_min_pct         NUMERIC(5,1) DEFAULT 20,
    airflow_max_m3_h         NUMERIC(8,1),
    power_max_kw             NUMERIC(6,2) DEFAULT 6.0,
    cooling_rate_per_minute  NUMERIC(4,2) DEFAULT 0.5,
    vibration_threshold_hz   NUMERIC(5,1) DEFAULT 200
);
```

## 7. `training_data` table
```sql
CREATE TABLE training_data (
    id               BIGSERIAL PRIMARY KEY,
    proposal_id      VARCHAR(128) NOT NULL,
    asset_id         VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    state_snapshot   JSONB NOT NULL,    -- digital_twin_state at rejection time
    proposed_action  JSONB NOT NULL,    -- what the LLM proposed
    physics_verdict  JSONB,             -- why the gate rejected it
    rejection_reason VARCHAR(500),
    llm_model        VARCHAR(64),
    llm_turns_taken  INTEGER,
    created_at       TIMESTAMPTZ DEFAULT NOW()
);
```

## 8. REST API wire formats

### POST /assets/{id}/telemetry — Request
```json
{
  "metric_type": "temperature",
  "value": 75.3,
  "unit": "celsius",
  "timestamp": "2026-06-08T14:32:45.123Z"
}
```

### GET /assets/{id}/twin — Response (key fields)
```json
{
  "asset_id": "asset-001",
  "current_metrics": {
    "temperature_c": 75.3,
    "humidity_pct": 55,
    "airflow_m3_h": 8000,
    "vibration_hz": 120,
    "power_kw": 4.2
  },
  "last_updated_timestamp": "2026-06-08T14:32:45Z",
  "window_state": {
    "points_in_window": 28,
    "window_full_at": 30,
    "is_dirty": false
  }
}
```

### LLM Tool schemas (four tools)
| Tool | Kind | Effect |
|------|------|--------|
| `get_asset_state(asset_id, lookback_minutes?)` | Observe | current twin + history |
| `propose_action(asset_id, action_type, target_value, rationale)` | Propose | creates a proposal_id |
| `run_physics_simulation(proposal_id, simulation_minutes?)` | Gate | pass/fail + predicted state |
| `get_analytics(asset_id, query)` | Observe | error_budget / past_actions / rejection_patterns |
