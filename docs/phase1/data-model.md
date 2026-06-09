# Phase 1 — Data Model (Postgres)

> The complete Postgres schema for Phase 1: tables, columns, indexes, and data types.
> All queries are transactional and replay-safe.

---

## 1. Overview

| Table | Role | Key fields |
|-------|------|-----------|
| `assets` | Registry of all managed assets | `asset_id`, `type`, `location` |
| `events` | Append-only telemetry log (source of truth) | `id` (cursor), `asset_id`, `timestamp`, `metric_type`, `value` |
| `digital_twin_state` | Derived read model (projector output) | `asset_id`, `metrics` (JSONB), `last_updated` |
| `projector_cursor` | Projector state (resumable) | `last_processed_event_id`, `updated_at` |
| `action_commands` | Actuation log (proposals + verdicts) | `command_id`, `asset_id`, `status`, `proposed_action` (JSONB) |
| `physics_models` | Per-asset physics parameters | `asset_id`, `type`, `temp_max_c`, `power_max_kw`, ... |
| `training_data` | Rejected proposals (for AI fine-tuning) | `proposal_id`, `state`, `rejection_reason` |

---

## 2. `assets` table

**Purpose:** Registry of all data-center assets managed by DCTS.

```sql
CREATE TABLE assets (
    asset_id VARCHAR(64) PRIMARY KEY,
    type VARCHAR(32) NOT NULL,  -- 'hvac-cooler', 'pdu', 'server', etc.
    location VARCHAR(128) NOT NULL,  -- 'row-a', 'rack-b7', etc.
    
    metadata JSONB,  -- Custom per-type metadata
    -- e.g., { "model": "AirFlow X1200", "installed": "2024-01-15", "vendor": "CoolCorp" }
    
    enabled BOOLEAN DEFAULT true,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    
    CONSTRAINT asset_id_format CHECK (asset_id ~ '^[a-z0-9\-]+$')
);

CREATE INDEX idx_assets_type ON assets(type);
CREATE INDEX idx_assets_location ON assets(location);
```

---

## 3. `events` table

**Purpose:** Append-only telemetry log; the source of truth.

```sql
CREATE TABLE events (
    id BIGSERIAL PRIMARY KEY,  -- Cursor: last_processed_id for projector
    
    asset_id VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    metric_type VARCHAR(32) NOT NULL,  -- 'temperature', 'humidity', 'airflow', 'vibration', 'power'
    value NUMERIC(10, 2) NOT NULL,  -- Sensor reading
    unit VARCHAR(16),  -- 'celsius', 'percent', 'm3/h', 'hz', 'kw'
    
    -- Event timestamp (when sensor measured; may differ from DB arrival time)
    event_timestamp TIMESTAMP WITH TIME ZONE NOT NULL,
    
    -- When the row was appended to the log
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    
    CONSTRAINT metric_type_check CHECK (
        metric_type IN ('temperature', 'humidity', 'airflow', 'vibration', 'power')
    )
);

-- Indexes for efficient querying
CREATE INDEX idx_events_asset_id ON events(asset_id);
CREATE INDEX idx_events_event_timestamp ON events(event_timestamp);
CREATE INDEX idx_events_asset_id_event_timestamp ON events(asset_id, event_timestamp DESC);
CREATE INDEX idx_events_asset_id_id ON events(asset_id, id);  -- For cursor tail
```

**Notes:**
- `id` is the **cursor**: the projector stores `last_processed_id`, then queries
  `SELECT * FROM events WHERE id > :cursor ORDER BY id LIMIT :batch`.
- `event_timestamp` (sensor time) ≠ `created_at` (DB arrival time). Use
  `event_timestamp` for the twin state (timestamp-guarded fold).
- All appends are sequential; no updates or deletes.

---

## 4. `digital_twin_state` table

**Purpose:** Derived read model (projector output).

```sql
CREATE TABLE digital_twin_state (
    asset_id VARCHAR(64) PRIMARY KEY REFERENCES assets(asset_id) ON DELETE CASCADE,
    
    -- Latest metrics (last-value fold, keyed by metric type)
    metrics JSONB NOT NULL,
    -- e.g.:
    -- {
    --   "temperature": { "v": 75.3, "ts": "2026-06-08T14:32:45Z" },
    --   "humidity": { "v": 55, "ts": "2026-06-08T14:32:45Z" },
    --   "airflow": { "v": 8000, "ts": "2026-06-08T14:32:30Z" },
    --   "vibration": { "v": 120, "ts": "2026-06-08T14:32:30Z" },
    --   "power": { "v": 4.2, "ts": "2026-06-08T14:32:45Z" }
    -- }
    
    last_updated TIMESTAMP WITH TIME ZONE NOT NULL,
    
    -- Window and analysis state
    window_full BOOLEAN DEFAULT false,  -- true if ≥30 points since last analysis
    is_dirty BOOLEAN DEFAULT false,  -- true if re-analysis is queued/pending
    last_analysis_id VARCHAR(128),  -- Foreign key to most recent analysis
    
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);

-- Unique so GET /twin/{asset_id} is a simple fetch
CREATE INDEX idx_digital_twin_state_asset_id ON digital_twin_state(asset_id);
CREATE INDEX idx_digital_twin_state_is_dirty ON digital_twin_state(is_dirty)
    WHERE is_dirty = true;  -- Partial index: only dirty assets
```

**Schema of `metrics` JSONB:**
```json
{
  "temperature": {
    "v": 75.3,                      // value
    "ts": "2026-06-08T14:32:45Z"    // sensor timestamp
  },
  "humidity": { ... },
  "airflow": { ... },
  "vibration": { ... },
  "power": { ... }
}
```

---

## 5. `projector_cursor` table

**Purpose:** Projector state; enables resumable replay.

```sql
CREATE TABLE projector_cursor (
    id INTEGER PRIMARY KEY CHECK (id = 1),  -- Singleton pattern
    
    last_processed_event_id BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    
    CONSTRAINT projector_cursor_singleton CHECK (id = 1)
);

-- Initialize
INSERT INTO projector_cursor (id, last_processed_event_id)
VALUES (1, 0)
ON CONFLICT (id) DO NOTHING;
```

**Usage:**
```sql
-- Projector tail loop:
BEGIN TRANSACTION;
  SELECT last_processed_event_id INTO :cursor FROM projector_cursor WHERE id = 1 FOR UPDATE;
  rows := SELECT * FROM events WHERE id > :cursor ORDER BY id LIMIT 1000;
  -- Process and upsert digital_twin_state ...
  UPDATE projector_cursor SET last_processed_event_id = :new_cursor WHERE id = 1;
COMMIT;
```

**Resumable after crash:**
- On restart, projector queries `:cursor` and resumes from there.
- Re-processing rows already folded is **idempotent** (timestamp-guarded fold).

---

## 6. `action_commands` table

**Purpose:** Actuation log; proposals and verdicts.

```sql
CREATE TABLE action_commands (
    command_id VARCHAR(64) PRIMARY KEY,
    
    asset_id VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    analysis_id VARCHAR(128),  -- Link to the analysis that generated this proposal
    
    -- LLM's proposed action
    proposed_action JSONB NOT NULL,
    -- e.g.:
    -- {
    --   "action_type": "set_airflow",
    --   "target_value": 8200,
    --   "rationale": "Temperature trending up; increase cooling."
    -- }
    
    -- Physics simulator verdict
    physics_verdict JSONB,  -- { "pass": true, "confidence": 0.92, ... }
    
    -- Final status (not a state machine; each stage is a row or update)
    status VARCHAR(32) NOT NULL,  -- 'Pending', 'Approved', 'Rejected', 'Dispatched'
    -- Pending: awaiting operator or re-analysis
    -- Approved: operator approved or auto-approved (pass physics)
    -- Rejected: operator rejected or physics failed
    -- Dispatched: actuation sent to asset
    
    rejection_reason VARCHAR(500),  -- Why rejected (if status='Rejected')
    operator_notes VARCHAR(500),  -- Operator annotations
    
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    approved_at TIMESTAMP WITH TIME ZONE,
    rejected_at TIMESTAMP WITH TIME ZONE,
    dispatched_at TIMESTAMP WITH TIME ZONE
);

CREATE INDEX idx_action_commands_asset_id ON action_commands(asset_id);
CREATE INDEX idx_action_commands_status ON action_commands(status);
CREATE INDEX idx_action_commands_created_at ON action_commands(created_at DESC);
```

---

## 7. `physics_models` table

**Purpose:** Per-asset (or per-type) physics constraints and safe limits.

```sql
CREATE TABLE physics_models (
    id BIGSERIAL PRIMARY KEY,
    
    asset_id VARCHAR(64) REFERENCES assets(asset_id),  -- NULL = fallback by type
    asset_type VARCHAR(32),  -- 'hvac-cooler', 'pdu', etc.
    
    -- Safe operating limits
    temp_max_c NUMERIC(5, 1) DEFAULT 78,
    temp_min_c NUMERIC(5, 1) DEFAULT 10,
    humidity_max_pct NUMERIC(5, 1) DEFAULT 70,
    humidity_min_pct NUMERIC(5, 1) DEFAULT 20,
    airflow_max_m3_h NUMERIC(8, 1),  -- Asset-specific max
    power_max_kw NUMERIC(6, 2) DEFAULT 6.0,
    
    -- Simulator parameters (deterministic physics model)
    cooling_rate_per_minute NUMERIC(4, 2) DEFAULT 0.5,  -- degrees C per minute
    -- (simplified model; Phase 2 can have per-asset calibration)
    
    vibration_threshold_hz NUMERIC(5, 1) DEFAULT 200,  -- Alert threshold
    
    metadata JSONB,  -- Extra simulator configuration
    
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    
    -- Uniqueness: one row per asset or one fallback per type
    CONSTRAINT physics_models_uniqueness 
        CHECK (
            (asset_id IS NOT NULL AND asset_type IS NULL) OR
            (asset_id IS NULL AND asset_type IS NOT NULL)
        )
);

CREATE UNIQUE INDEX idx_physics_models_asset_id ON physics_models(asset_id)
    WHERE asset_id IS NOT NULL;
CREATE UNIQUE INDEX idx_physics_models_asset_type ON physics_models(asset_type)
    WHERE asset_type IS NOT NULL;
```

**Lookup strategy:**
```sql
-- For a specific asset, find its physics model (asset-specific, then fallback)
SELECT * FROM physics_models
WHERE asset_id = :asset_id
   OR (asset_id IS NULL AND asset_type = (SELECT type FROM assets WHERE asset_id = :asset_id))
ORDER BY asset_id DESC NULLS LAST
LIMIT 1;
```

---

## 8. `training_data` table

**Purpose:** Store rejected proposals for AI fine-tuning / few-shot learning.

```sql
CREATE TABLE training_data (
    id BIGSERIAL PRIMARY KEY,
    
    proposal_id VARCHAR(128) NOT NULL,
    asset_id VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    
    -- Full context at time of rejection
    state_snapshot JSONB NOT NULL,  -- digital_twin_state at that time
    proposed_action JSONB NOT NULL,  -- What the LLM proposed
    
    physics_verdict JSONB,  -- Why the gate rejected it
    rejection_reason VARCHAR(500),  -- Friendly explanation
    
    -- Metadata for fine-tuning
    llm_model VARCHAR(64),  -- 'mistral-7b', etc.
    llm_turns_taken INTEGER,
    
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);

CREATE INDEX idx_training_data_asset_id ON training_data(asset_id);
CREATE INDEX idx_training_data_created_at ON training_data(created_at DESC);
```

---

## 9. Constraints & triggers

### Referential integrity
```sql
-- No cascading deletes on assets (operator must migrate/remove manually)
-- But digital_twin_state cascades if an asset is deleted
```

### Projector idempotence
The **timestamp-guarded fold** is the key to idempotence:

```python
# Projector pseudocode
def fold_event(event):
    current_value, current_ts = metrics.get(event.metric_type, (None, None))
    
    # Only update if this event is newer
    if event.event_timestamp > current_ts:
        metrics[event.metric_type] = (event.value, event.event_timestamp)
```

This is implemented in application code (not a trigger), but the invariant is:
- A row with an older `event_timestamp` **never overwrites** a newer one.
- Re-processing the same row is a no-op.

---

## 10. Typical queries

### Projector tail (every 200 ms)
```sql
SELECT id, asset_id, metric_type, value, event_timestamp
FROM events
WHERE id > :last_cursor
ORDER BY id
LIMIT 1000;
```

### Get current twin for asset
```sql
SELECT metrics, last_updated, is_dirty, window_full
FROM digital_twin_state
WHERE asset_id = :asset_id;
```

### Get dirty assets (analysis pending)
```sql
SELECT asset_id
FROM digital_twin_state
WHERE is_dirty = true
LIMIT 10;  -- Batch size for worker pool
```

### Get pending actions for operator review
```sql
SELECT command_id, asset_id, proposed_action, physics_verdict, created_at
FROM action_commands
WHERE status = 'Pending'
ORDER BY created_at ASC;
```

### Get analysis history
```sql
SELECT command_id, analysis_id, proposed_action, status, created_at
FROM action_commands
WHERE asset_id = :asset_id
ORDER BY created_at DESC
LIMIT 20;
```

---

## 11. Migrations (from empty DB)

```sql
-- Phase 1 baseline
CREATE TABLE assets ( ... );
CREATE TABLE events ( ... );
CREATE TABLE digital_twin_state ( ... );
CREATE TABLE projector_cursor ( ... );
CREATE TABLE action_commands ( ... );
CREATE TABLE physics_models ( ... );
CREATE TABLE training_data ( ... );
```

Future migrations (Phase 2):
- Add Redis cache metadata columns (if needed).
- Add Kafka offset tracking (consumer group state).
- Add analytics / materialized views for dashboards.

---

## 12. Scaling notes

| Concern | Phase 1 | Phase 2 |
|---------|---------|---------|
| Table size | 1M rows/week (events) | 100M rows/week → archive to cold storage |
| Indexes | Indexes on hot queries | Partitioning by asset_id + time |
| Vacuum | Autovacuum default | May tune for OLTP workload |
| Backup | Standard Postgres dumps | Continuous replication (standby) |

For Phase 1, **no special tuning needed**; Postgres defaults are fine at 25 rps × 5
assets.
