# User Journey — DCTS

## Actor: Data-Center SRE / Operator

---

### Flow 1: Normal telemetry ingest (automated, no human)
1. Load generator / sensors POST readings every 200 ms to
   `POST /assets/asset-001/telemetry` (metric_type, value, unit, timestamp).
2. Ingest service validates the metric type and appends the row to the `events` table.
3. Returns `202 Accepted` with the `sequence_id` (events.id cursor position).
4. **Expected Result:** The event is durable in Postgres; write latency ≤ 50 ms.

### Flow 2: Twin projection & read
1. Projector polls every 200 ms: `SELECT * FROM events WHERE id > :cursor`.
2. For each new event, applies timestamp-guarded last-value fold to `digital_twin_state`.
3. Operator opens the React dashboard → hits `GET /assets/asset-001/twin`.
4. **Expected Result:** Latest per-metric values visible within ~200–500 ms of ingest.

### Flow 3: Automated AI analysis (happy path — action approved)
1. A 30-point telemetry window fills for an asset → projector marks it `window_full`.
2. `AnalysisScheduler` picks the dirty asset, submits to a worker in the pool.
3. Optimizer starts a ReAct cycle (~50 s):
   - **Observe:** calls `get_asset_state(asset_id)` → receives current metrics,
     constraints, and 30-min history.
   - **Reason:** Mistral LLM reasons about the data (up to 3 turns, ~30 s).
   - **Act:** calls `propose_action(set_airflow, 8500, rationale)`.
   - Physics simulator runs forward model (≤20 s) → `pass: true, confidence: 0.92`.
   - **Observe verdict:** `Approved` — action dispatched to asset adapter.
4. `ActionCommand{status: Approved}` persisted; `GET /action_commands` shows it.
5. **Expected Result:** Asset actuation dispatched; operator sees no alert.

### Flow 4: Automated AI analysis (physics gate rejects)
1. Same as Flow 3, but the physics sim returns `pass: false` (e.g., predicted T > T_max).
2. Rejection reason returned as the LLM Observation; LLM re-reasons (if turns remain).
3. If all turns exhausted or LLM accepts the rejection:
   - `ActionCommand{status: Pending}` persisted.
   - Operator receives an escalation notification.
   - Rejected `(proposal, state, reason)` stored in `training_data` for fine-tuning.
4. **Expected Result:** Operator sees the pending action in the review queue.

### Flow 5: Operator review
1. Operator opens `GET /action_commands?status=Pending`.
2. Sees the proposal: action type, target value, rationale, physics rejection reason.
3. **Approve:** `POST /action_commands/{id}/approve` → action dispatched.
4. **Reject:** `POST /action_commands/{id}/reject` with reason → status = Rejected.
5. **Expected Result:** Queue cleared; all decisions are auditable in `action_commands`.

### Flow 6: Replay / rebuild (event sourcing guarantee)
1. Operator calls `POST /debug/replay` with `from_event_id: 0`.
2. Projector cursor is reset; `digital_twin_state` is truncated.
3. All events are re-folded from the beginning → twin rebuilt byte-identically.
4. **Expected Result:** State identical to what it was before the replay; correctness proven.
