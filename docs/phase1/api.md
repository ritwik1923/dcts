# Phase 1 — REST API Specification

> The HTTP endpoints for Phase 1: ingest, twin query, analysis status, and operator
> review. All responses use standard HTTP semantics; no Kafka. All times are UTC.

---

## 1. Base URL and authentication

```
Base: http://localhost:8080
(or https://dcts.example.com)

Authentication: (Phase 1 omits auth for simplicity; add in Phase 2)
```

---

## 2. Telemetry ingest

### `POST /assets/{asset_id}/telemetry`

**Purpose:** Append a sensor reading to the telemetry stream.

**Path parameters:**
- `asset_id` (required, string): unique asset identifier (e.g., `asset-001`)

**Request body:**
```json
{
  "metric_type": "temperature",
  "value": 75.3,
  "unit": "celsius",
  "timestamp": "2026-06-08T14:32:45.123Z"
}
```

**Field descriptions:**
- `metric_type` (required): one of `temperature`, `humidity`, `airflow`, `vibration`,
  `power`
- `value` (required): numeric measurement
- `unit` (required): measurement unit (e.g., `celsius`, `percent`, `m3/h`, `hz`,
  `kw`)
- `timestamp` (required, ISO 8601): when the sensor was read

**Response: 202 Accepted**
```json
{
  "event_id": "evt-001a2b3c",
  "asset_id": "asset-001",
  "status": "appended",
  "sequence_id": 12345
}
```

**Response: 400 Bad Request**
```json
{
  "error": "invalid_metric_type",
  "details": "metric_type must be one of: temperature, humidity, airflow, vibration, power"
}
```

**Response: 404 Not Found**
```json
{
  "error": "asset_not_found",
  "details": "asset_id 'asset-999' does not exist in the registry"
}
```

**Notes:**
- Always returns 202; storage is durable to Postgres `events` table.
- The sequence_id is the `events.id` (cursor position), useful for clients that
  want to verify ordering.
- Duplicate prevention: if the same (asset_id, timestamp, metric_type, value) is
  sent twice, the second is stored as a separate event (not de-duped). Idempotence
  is the projector's responsibility (timestamp-guarded fold).

---

## 3. Twin state query

### `GET /assets/{asset_id}/twin`

**Purpose:** Read the current DigitalTwinState for an asset.

**Path parameters:**
- `asset_id` (required, string)

**Query parameters:**
- `include_history` (optional, boolean, default=false): if true, include the
  `history_last_30m` array.
- `include_last_analysis` (optional, boolean, default=false): if true, include the
  last completed analysis result.

**Response: 200 OK**
```json
{
  "asset_id": "asset-001",
  "type": "hvac-cooler",
  "location": "row-a",
  "current_metrics": {
    "temperature_c": 75.3,
    "humidity_pct": 55,
    "airflow_m3_h": 8000,
    "vibration_hz": 120,
    "power_kw": 4.2
  },
  "last_updated_timestamp": "2026-06-08T14:32:45.123Z",
  "constraints": {
    "temp_max_c": 78,
    "humidity_max_pct": 70,
    "power_max_kw": 6.0,
    "pue_target": 1.8
  },
  "window_state": {
    "points_in_window": 28,
    "window_full_at": 30,
    "is_dirty": false,
    "next_analysis_eta_seconds": 22
  },
  "history_last_30m": [
    {
      "timestamp": "2026-06-08T14:02:00Z",
      "temperature_c": 73.1,
      "humidity_pct": 56,
      "airflow_m3_h": 7900,
      "vibration_hz": 118,
      "power_kw": 4.1
    }
  ],
  "last_analysis": {
    "analysis_id": "an-xyz123",
    "completed_at": "2026-06-08T14:30:00Z",
    "cycle_duration_seconds": 48.5,
    "proposed_action": {
      "action_type": "set_airflow",
      "target_value": 8200,
      "rationale": "Trending up; increase cooling."
    },
    "verdict": {
      "status": "Approved",
      "confidence": 0.92,
      "reason": "Safe within all constraints."
    }
  }
}
```

**Response: 404 Not Found**
```json
{
  "error": "asset_not_found",
  "details": "asset_id 'asset-999' does not exist."
}
```

---

## 4. All assets twin states (snapshot)

### `GET /twins`

**Purpose:** Get a snapshot of all asset DigitalTwinStates (for dashboards).

**Query parameters:**
- `only_dirty` (optional, boolean, default=false): if true, only return assets
  pending analysis.

**Response: 200 OK**
```json
{
  "timestamp": "2026-06-08T14:33:00Z",
  "assets": [
    {
      "asset_id": "asset-001",
      "type": "hvac-cooler",
      "location": "row-a",
      "current_metrics": { ... },
      "last_updated_timestamp": "2026-06-08T14:32:45.123Z",
      "is_dirty": false
    },
    {
      "asset_id": "asset-002",
      "type": "pdu",
      "location": "row-a",
      "current_metrics": { ... },
      "last_updated_timestamp": "2026-06-08T14:32:50.456Z",
      "is_dirty": true
    }
  ]
}
```

---

## 5. Analysis status & history

### `GET /assets/{asset_id}/analyses`

**Purpose:** Retrieve completed analyses for an asset (paginated history).

**Path parameters:**
- `asset_id` (required)

**Query parameters:**
- `limit` (optional, integer, default=20): max results per page
- `offset` (optional, integer, default=0): pagination offset
- `status` (optional, string): filter by verdict status (`Approved`, `Pending`,
  `Rejected`)

**Response: 200 OK**
```json
{
  "asset_id": "asset-001",
  "total_count": 47,
  "page": {
    "offset": 0,
    "limit": 20
  },
  "analyses": [
    {
      "analysis_id": "an-xyz123",
      "timestamp": "2026-06-08T14:30:00Z",
      "cycle_duration_seconds": 48.5,
      "llm_turns": 2,
      "proposed_action": {
        "action_type": "set_airflow",
        "target_value": 8200,
        "rationale": "Trending up; increase cooling."
      },
      "physics_simulation_result": {
        "pass": true,
        "confidence": 0.92,
        "predicted_state": { ... }
      },
      "verdict": {
        "status": "Approved",
        "reason": null
      },
      "dispatched_at": "2026-06-08T14:30:02Z"
    },
    {
      "analysis_id": "an-xyz122",
      "timestamp": "2026-06-08T14:25:00Z",
      "cycle_duration_seconds": 50.2,
      "llm_turns": 3,
      "proposed_action": { ... },
      "physics_simulation_result": {
        "pass": false,
        "confidence": 0.88,
        "reason": "Would violate T_max constraint"
      },
      "verdict": {
        "status": "Pending",
        "reason": "Physics gate rejected; awaiting operator review"
      },
      "dispatched_at": null
    }
  ]
}
```

---

## 6. Action commands (operator review)

### `GET /action_commands`

**Purpose:** List all proposed actions (pending operator approval or rejected).

**Query parameters:**
- `status` (optional): filter by `Pending`, `Approved`, `Rejected`, `Dispatched`
- `asset_id` (optional): filter by asset
- `limit`, `offset`: pagination

**Response: 200 OK**
```json
{
  "total": 5,
  "page": { "offset": 0, "limit": 20 },
  "commands": [
    {
      "command_id": "cmd-001",
      "asset_id": "asset-001",
      "analysis_id": "an-xyz122",
      "proposed_action": {
        "action_type": "set_airflow",
        "target_value": 8200
      },
      "rationale": "Trending up; increase cooling.",
      "physics_verdict": {
        "pass": false,
        "reason": "Would violate T_max"
      },
      "status": "Pending",
      "created_at": "2026-06-08T14:25:00Z",
      "assigned_to": null,
      "notes": null
    }
  ]
}
```

### `POST /action_commands/{command_id}/approve`

**Purpose:** Operator approves a Pending action for immediate dispatch.

**Request body (optional):**
```json
{
  "notes": "Approved by operator; acceptable risk given maintenance window."
}
```

**Response: 200 OK**
```json
{
  "command_id": "cmd-001",
  "status": "Approved",
  "dispatched_at": "2026-06-08T14:31:00Z",
  "notes": "Approved by operator; acceptable risk given maintenance window."
}
```

### `POST /action_commands/{command_id}/reject`

**Purpose:** Operator rejects a proposed action.

**Request body:**
```json
{
  "reason": "Too risky during operating hours; retry after hours."
}
```

**Response: 200 OK**
```json
{
  "command_id": "cmd-001",
  "status": "Rejected",
  "reason": "Too risky during operating hours; retry after hours.",
  "rejected_at": "2026-06-08T14:31:00Z"
}
```

---

## 7. Asset registry

### `GET /assets`

**Purpose:** List all registered assets.

**Response: 200 OK**
```json
{
  "total": 5,
  "assets": [
    {
      "asset_id": "asset-001",
      "type": "hvac-cooler",
      "location": "row-a",
      "metadata": {
        "model": "AirFlow X1200",
        "installed": "2024-01-15"
      }
    },
    {
      "asset_id": "asset-002",
      "type": "pdu",
      "location": "row-a",
      "metadata": { ... }
    }
  ]
}
```

### `POST /assets`

**Purpose:** Register a new asset (for scaling up).

**Request body:**
```json
{
  "asset_id": "asset-006",
  "type": "hvac-cooler",
  "location": "row-b",
  "metadata": {
    "model": "AirFlow X1200"
  }
}
```

**Response: 201 Created**
```json
{
  "asset_id": "asset-006",
  "created_at": "2026-06-08T14:33:00Z"
}
```

### `DELETE /assets/{asset_id}`

**Purpose:** Deregister an asset (for scaling down). All future telemetry for this
asset is rejected.

**Response: 204 No Content**

---

## 8. System status / health

### `GET /health`

**Purpose:** Liveness probe.

**Response: 200 OK**
```json
{
  "status": "healthy",
  "timestamp": "2026-06-08T14:33:00Z",
  "components": {
    "postgres": "up",
    "projector": "running",
    "analysis_pool": {
      "active_workers": 3,
      "queue_depth": 1,
      "idle_workers": 2
    }
  }
}
```

---

## 9. Debugging / diagnostics

### `GET /debug/projector_cursor`

**Purpose:** See the current projector state (cursor position).

**Response: 200 OK**
```json
{
  "last_processed_event_id": 12345,
  "as_of_timestamp": "2026-06-08T14:33:00Z",
  "lag_vs_latest_event": {
    "event_count": 2,
    "estimated_lag_ms": 50
  }
}
```

### `POST /debug/replay`

**Purpose:** Reset projector and rebuild DigitalTwinState from scratch.

**Request body:**
```json
{
  "from_event_id": 0
}
```

**Response: 202 Accepted**
```json
{
  "task_id": "replay-001",
  "status": "started",
  "message": "Replaying events from id=0; this may take a moment."
}
```

### `GET /debug/replay/{task_id}`

**Purpose:** Check replay progress.

**Response: 200 OK**
```json
{
  "task_id": "replay-001",
  "status": "in_progress",
  "events_processed": 5000,
  "events_total": 50000,
  "percent_complete": 10,
  "eta_seconds": 450
}
```

---

## 10. Error codes

| HTTP Status | Error Code | Meaning |
|-------------|-----------|---------|
| 202 | `appended` | Telemetry successfully appended |
| 400 | `invalid_metric_type` | Unknown metric type |
| 400 | `invalid_timestamp` | Timestamp malformed or in future |
| 400 | `invalid_value` | Value out of range or wrong type |
| 404 | `asset_not_found` | Asset does not exist |
| 404 | `command_not_found` | Action command does not exist |
| 409 | `asset_already_exists` | Asset ID is already registered |
| 409 | `command_not_pending` | Cannot approve a non-Pending command |
| 500 | `database_error` | Internal database failure |
| 503 | `service_unavailable` | Service is restarting or degraded |

---

## 11. Rate limiting

Phase 1 has **no explicit rate limiting**, but:

- **Ingest:** designed for 25 rps total; if you consistently exceed this, the
  projector lag will grow (monitor via `/debug/projector_cursor`).
- **Read APIs:** no quota; suitable for internal dashboards.
- **Operator APIs:** low QPS expected; no quota.

For Phase 2, add:
- Token bucket per asset for ingest.
- Dashboard query quota.

---

## 12. Versioning

All endpoints are version 1 (implicit in URL path). Future breaking changes will use
`/v2/...` or similar.
