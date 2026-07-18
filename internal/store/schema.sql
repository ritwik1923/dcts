-- Phase 1 — DCTS Postgres schema (docs/phase1/data-model.md). Idempotent.

CREATE TABLE IF NOT EXISTS assets (
    asset_id   VARCHAR(64) PRIMARY KEY,
    type       VARCHAR(32) NOT NULL,
    location   VARCHAR(128) NOT NULL,
    metadata   JSONB,
    enabled    BOOLEAN DEFAULT true,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    updated_at TIMESTAMPTZ DEFAULT NOW(),
    CONSTRAINT asset_id_format CHECK (asset_id ~ '^[a-z0-9\-]+$')
);
CREATE INDEX IF NOT EXISTS idx_assets_type ON assets(type);

-- Append-only telemetry log; the source of truth (write path).
CREATE TABLE IF NOT EXISTS events (
    id              BIGSERIAL PRIMARY KEY,            -- projector cursor
    asset_id        VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    metric_type     VARCHAR(32) NOT NULL,
    value           NUMERIC(10, 2) NOT NULL,
    unit            VARCHAR(16),
    trace_id        TEXT,                             -- correlation id
    event_timestamp TIMESTAMPTZ NOT NULL,             -- sensor time (guards the fold)
    created_at      TIMESTAMPTZ DEFAULT NOW(),
    CONSTRAINT metric_type_check CHECK (
        metric_type IN ('temperature','humidity','airflow','vibration','power','workload',
                        'water_intake','water_outlet','water_capacity','outlet_temp',
                        'power_intake','power_outtake','current_wattage','power_capacity'))
);
ALTER TABLE events ADD COLUMN IF NOT EXISTS trace_id TEXT;
CREATE INDEX IF NOT EXISTS idx_events_asset_id_id ON events(asset_id, id);

-- Migrate the metric vocabulary on pre-existing databases (the inline CHECK above only
-- applies on first CREATE). Drop + re-add so older DBs accept the supply-node metrics.
ALTER TABLE events DROP CONSTRAINT IF EXISTS metric_type_check;
ALTER TABLE events ADD CONSTRAINT metric_type_check CHECK (
    metric_type IN ('temperature','humidity','airflow','vibration','power','workload',
                    'water_intake','water_outlet','water_capacity','outlet_temp',
                    'power_intake','power_outtake','current_wattage','power_capacity'));

-- Derived read model (read path); 1:1 with asset.
CREATE TABLE IF NOT EXISTS digital_twin_state (
    asset_id         VARCHAR(64) PRIMARY KEY REFERENCES assets(asset_id) ON DELETE CASCADE,
    metrics          JSONB NOT NULL DEFAULT '{}'::jsonb,  -- {metric: {v, ts}}
    last_updated     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    points_in_window INTEGER DEFAULT 0,
    window_full      BOOLEAN DEFAULT false,
    is_dirty         BOOLEAN DEFAULT false,
    last_analysis_id VARCHAR(128),
    updated_at       TIMESTAMPTZ DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_dts_is_dirty ON digital_twin_state(is_dirty) WHERE is_dirty;

-- Projector cursor (singleton; resumable / replay).
CREATE TABLE IF NOT EXISTS projector_cursor (
    id                      INTEGER PRIMARY KEY CHECK (id = 1),
    last_processed_event_id BIGINT NOT NULL DEFAULT 0,
    updated_at              TIMESTAMPTZ DEFAULT NOW()
);
INSERT INTO projector_cursor (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- Actuation log: proposals + verdicts.
CREATE TABLE IF NOT EXISTS action_commands (
    command_id             VARCHAR(64) PRIMARY KEY,
    asset_id               VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    analysis_id            VARCHAR(128),
    proposed_action        JSONB NOT NULL,
    physics_verdict        JSONB,
    status                 VARCHAR(32) NOT NULL,  -- Pending|Approved|Rejected
    rejection_reason       VARCHAR(500),
    operator_notes         VARCHAR(500),
    llm_turns              INTEGER,
    cycle_duration_seconds NUMERIC(8, 2),
    created_at             TIMESTAMPTZ DEFAULT NOW(),
    approved_at            TIMESTAMPTZ,
    rejected_at            TIMESTAMPTZ,
    dispatched_at          TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_ac_asset ON action_commands(asset_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_ac_status ON action_commands(status);

-- Per-asset OR per-type physics constraints + sim parameters.
CREATE TABLE IF NOT EXISTS physics_models (
    id                      BIGSERIAL PRIMARY KEY,
    asset_id                VARCHAR(64) REFERENCES assets(asset_id),
    asset_type              VARCHAR(32),
    temp_max_c              NUMERIC(5,1) DEFAULT 78,
    temp_min_c              NUMERIC(5,1) DEFAULT 10,
    humidity_max_pct        NUMERIC(5,1) DEFAULT 70,
    humidity_min_pct        NUMERIC(5,1) DEFAULT 20,
    airflow_max_m3_h        NUMERIC(8,1) DEFAULT 12000,
    power_max_kw            NUMERIC(6,2) DEFAULT 6.0,
    cooling_rate_per_minute NUMERIC(4,2) DEFAULT 0.5,
    vibration_threshold_hz  NUMERIC(5,1) DEFAULT 200,
    pue_target              NUMERIC(4,2) DEFAULT 1.8,
    metadata                JSONB,
    CONSTRAINT physics_models_uniqueness CHECK (
        (asset_id IS NOT NULL AND asset_type IS NULL) OR
        (asset_id IS NULL AND asset_type IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_pm_asset_id ON physics_models(asset_id) WHERE asset_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_pm_asset_type ON physics_models(asset_type) WHERE asset_type IS NOT NULL;

-- Supply-node capacity limits (graph topology). water_capacity_l_min sizes a pump's
-- outlet; power_capacity_w sizes a PDU. Added via ALTER so existing DBs pick them up.
ALTER TABLE physics_models ADD COLUMN IF NOT EXISTS water_capacity_l_min NUMERIC(8,1) DEFAULT 60;
ALTER TABLE physics_models ADD COLUMN IF NOT EXISTS power_capacity_w      NUMERIC(10,1) DEFAULT 5000;

INSERT INTO physics_models (asset_type, temp_max_c, power_max_kw, airflow_max_m3_h, water_capacity_l_min, power_capacity_w)
VALUES ('hvac-cooler',78,6.0,12000,60,5000),
       ('pdu',80,8.0,9000,60,5000),
       ('server',85,5.0,9000,60,5000),
       ('water-pump',95,2.0,9000,60,5000)
ON CONFLICT DO NOTHING;

-- Graph edges: a target (server) drawn from supply nodes (water pumps, PDUs). An
-- active=true row is a live connection (solid line); active=false is a registered
-- backup (dashed line). One row per (target, supply, connection_type); toggled by the
-- optimizer's connect_resource / disconnect_resource actions.
CREATE TABLE IF NOT EXISTS resource_edges (
    id              BIGSERIAL PRIMARY KEY,
    target_asset_id VARCHAR(64) NOT NULL REFERENCES assets(asset_id) ON DELETE CASCADE,
    supply_asset_id VARCHAR(64) NOT NULL REFERENCES assets(asset_id) ON DELETE CASCADE,
    connection_type VARCHAR(16) NOT NULL,                  -- 'coolant' | 'power'
    active          BOOLEAN NOT NULL DEFAULT true,
    created_at      TIMESTAMPTZ DEFAULT NOW(),
    activated_at    TIMESTAMPTZ,
    deactivated_at  TIMESTAMPTZ,
    CONSTRAINT edge_not_self CHECK (target_asset_id <> supply_asset_id),
    CONSTRAINT edge_unique UNIQUE (target_asset_id, supply_asset_id, connection_type)
);
CREATE INDEX IF NOT EXISTS idx_edges_target ON resource_edges(target_asset_id);
CREATE INDEX IF NOT EXISTS idx_edges_supply ON resource_edges(supply_asset_id);

-- Rejected proposals (for later few-shot / fine-tuning).
CREATE TABLE IF NOT EXISTS training_data (
    id               BIGSERIAL PRIMARY KEY,
    proposal_id      VARCHAR(128) NOT NULL,
    asset_id         VARCHAR(64) NOT NULL REFERENCES assets(asset_id),
    state_snapshot   JSONB NOT NULL,
    proposed_action  JSONB NOT NULL,
    physics_verdict  JSONB,
    rejection_reason VARCHAR(500),
    llm_model        VARCHAR(64),
    llm_turns_taken  INTEGER,
    created_at       TIMESTAMPTZ DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_td_asset ON training_data(asset_id, created_at DESC);
