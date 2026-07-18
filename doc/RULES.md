# AI Coding Rules — DCTS

## 1. No Placeholders
Write complete, executable code. Never leave `// TODO: implement this` stubs.
Every function — including the physics forward model, the projector fold, and the
ReAct loop — must be fully implemented with the actual math or logic.

## 2. Interface Separation (Phase 1 → Phase 2 seams)
Every component that will be swapped in Phase 2 MUST be accessed through its
interface, not the concrete type, even in Phase 1:
- `EventStream` — do not call Postgres directly from the projector; go through the
  interface.
- `TwinReader` — do not open a Postgres connection inside the optimizer; use the
  interface.
- `LLMClient` — the ReAct loop MUST NOT import any Mistral-specific type; depend
  only on the interface.
- `PhysicsSimulator` — the actuation service calls the interface; the in-process
  implementation is injected via constructor.
- `AnalysisQueue` — the scheduler puts assets on the queue via the interface.

This is what makes Phase 2 an **adapter swap**, not a rewrite.

## 3. Idempotence is mandatory
The projector fold MUST be timestamp-guarded:
```go
if event.EventTimestamp.After(stored.TS) {
    metrics[event.MetricType] = MetricValue{V: event.Value, TS: event.EventTimestamp}
}
```
Never overwrite a newer value with an older one. This must hold under crash + replay,
redelivery, and the rebuild (`POST /debug/replay`) flow.

## 4. Physics separation
All safe-limit constants and forward-model math live in `internal/physics/`.
No physics constants are hard-coded elsewhere. Validation uses the `physics_models`
table (asset-specific → type fallback) — never a hardcoded number.

## 5. Performance
- The projector poll loop uses `time.NewTicker(200 * time.Millisecond)`.
- No heavy allocations inside the projector tick (pre-allocate batch slice).
- The ReAct loop is bounded: respect `REACT_MAX_TURNS` and the `LLM_TIMEOUT_S`
  deadline using `context.WithTimeout`.
- Physics simulator must respect `PHYSICS_SIM_TIMEOUT_S`; return an error, not panic,
  on timeout.

## 6. Error handling
- The projector MUST NOT crash on a single bad event. Log the error, skip the row,
  advance the cursor, continue.
- The LLM loop catches malformed tool-call arguments and returns the error string as
  the tool Observation (the agent sees it and can retry).
- Division by zero in the physics model: clamp denominators to a minimum (e.g., 1 cm).
- `POST /debug/replay` MUST be protected: require an explicit confirmation flag to
  prevent accidental data loss in production.

## 7. Testing discipline
- Every new function MUST have a unit test before the PR is merged.
- Use `FakeLLMClient` for all optimizer unit tests — no real network calls in L1.
- Use `testcontainers-go` (Redpanda + Postgres) for L2 integration tests.
- L3 contract tests snapshot the 4 tool JSON schemas — a schema change requires an
  explicit review comment acknowledging the LLM contract change.
- L4 load test (`cmd/loadgen`) is run before merging any projector or ingest changes.

## 8. Commit discipline
- Each numbered section in IMPLEMENTATION.md (1.1, 1.2, …) corresponds to at most
  one logical Git commit.
- Do NOT bundle the projector (1.3) and the optimizer (1.6) in the same commit.
- Each commit passes `go vet + golangci-lint + all L1 tests` before push.

## 9. No direct LLM hardware actuation
The `propose_action` tool MUST NOT dispatch to an asset adapter directly. It MUST go
through `Validation.Decide` + the actuation gate. If `Decide` passes → dispatch; if
not → `Pending`. This is a hard security rule: the LLM proposes, physics validates,
only then does hardware change.
