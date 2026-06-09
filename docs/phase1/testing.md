# Phase 1 — Testing Strategy

> Test engineering architecture for Phase 1: layers, fixtures, load simulation, SLOs,
> and CI gates. **Timing-aware:** tests verify that analysis cycles complete in
> ≤50 s and the system keeps up with 25 rps.

---

## 1. Test pyramid & layers

```
                     /\
                    /  \        E2E (1–2 scenarios)
                   /    \       • 5 assets, 25 rps for 5 min
                  /──────\      • Verify final state
                 /        \
                /          \     Integration (5–10 tests)
               /            \    • Projector + twin API
              /──────────────\   • Analysis scheduler + mocks
             /                \
            /                  \  Unit (50–100 tests)
           /                    \ • Each component in isolation
          /────────────────────────\

L0: Unit
  - DataModel (Postgres queries, JSONB ops)
  - Projector (idempotence, cursor management)
  - Optimizer (ReAct loop mock, tool calling)
  - PhysicsSimulator (deterministic, bounded)

L1: Component integration
  - Ingest API + events table
  - Projector + digital_twin_state
  - Analysis scheduler + worker pool
  - Optimizer + LLM mock

L2: System (single process)
  - All components together
  - 25 rps load for 300 s
  - Verify timing SLOs

L3: E2E (rare)
  - Full stack (API, Postgres, LLM, simulator)
  - Real or mocked sensors
  - Operator flow (approve/reject)
```

---

## 2. Test fixtures & helpers

### Postgres testcontainer
```python
@pytest.fixture(scope="session")
def postgres():
    """Spin up a Postgres container for the test session."""
    container = PostgresContainer("postgres:15")
    with container:
        yield container.get_connection_string()
        # teardown: container stops

@pytest.fixture
def db_session(postgres):
    """Transactional session per test; rollback after each test."""
    connection = psycopg2.connect(postgres)
    cursor = connection.cursor()
    
    cursor.execute("""
        CREATE TABLE IF NOT EXISTS assets ( ... );
        CREATE TABLE IF NOT EXISTS events ( ... );
        ...
    """)
    connection.commit()
    
    yield connection
    
    # Rollback: all test data is gone
    connection.rollback()
    connection.close()
```

### Fake LLM client
```python
class FakeLLMClient(LLMClient):
    """Mock LLM that always returns a fixed proposal."""
    
    def reason(self, state, constraints, tools, max_turns=3):
        # Hardcoded: increase airflow by 5%
        return ReasoningResult(
            proposal=ProposalAction(
                action_type="set_airflow",
                target_value=state.metrics['airflow']['v'] * 1.05,
                rationale="Test proposal"
            ),
            turns_taken=1,
            errors=[]
        )
```

### Fake physics simulator
```python
class FakePhysicsSimulator(PhysicsSimulator):
    """Deterministic simulator for tests."""
    
    def __init__(self, fail_on_high_power=False):
        self.fail_on_high_power = fail_on_high_power
    
    def simulate(self, proposal, current_state, minutes=5):
        new_power = current_state.power * 1.1  # Simple model
        
        if self.fail_on_high_power and new_power > 5.0:
            return SimulationResult(
                pass_=False,
                reason="Power would exceed 5 kW"
            )
        
        return SimulationResult(
            pass_=True,
            predicted_state=State(...),
            confidence=0.95
        )
```

---

## 3. Unit tests

### Data model idempotence
```python
def test_projector_idempotent_fold(db_session):
    """Re-processing the same event is a no-op."""
    
    # Insert event
    db_session.execute(
        "INSERT INTO events (asset_id, metric_type, value, event_timestamp) "
        "VALUES (%s, %s, %s, %s)",
        ("asset-001", "temperature", 75.3, "2026-06-08T14:00:00Z")
    )
    
    # Fold event
    projector = Projector(db_session)
    projector.process_batch()
    
    # Read state
    state1 = db_session.execute(
        "SELECT metrics FROM digital_twin_state WHERE asset_id = 'asset-001'"
    ).fetchone()
    
    # Re-process (simulate crash recovery)
    projector.process_batch()
    
    # State unchanged
    state2 = db_session.execute(
        "SELECT metrics FROM digital_twin_state WHERE asset_id = 'asset-001'"
    ).fetchone()
    
    assert state1 == state2
```

### Timestamp-guarded fold
```python
def test_projector_timestamp_guarded(db_session):
    """Older events don't overwrite newer ones."""
    
    # Insert newer event first
    db_session.execute(
        "INSERT INTO events (asset_id, metric_type, value, event_timestamp) "
        "VALUES (%s, %s, %s, %s)",
        ("asset-001", "temperature", 80.0, "2026-06-08T14:02:00Z")
    )
    projector.process_batch()
    
    # Insert older event
    db_session.execute(
        "INSERT INTO events (asset_id, metric_type, value, event_timestamp) "
        "VALUES (%s, %s, %s, %s)",
        ("asset-001", "temperature", 70.0, "2026-06-08T14:01:00Z")
    )
    projector.process_batch()
    
    # Final state should still be 80.0
    state = db_session.execute(
        "SELECT metrics->'temperature'->>'v' FROM digital_twin_state WHERE asset_id = 'asset-001'"
    ).fetchone()[0]
    
    assert float(state) == 80.0
```

### ReAct loop bounded
```python
def test_react_loop_bounded_turns(fake_llm):
    """LLM reasoning stops at max_turns."""
    
    fake_llm.configure(always_call_tools=True)
    
    optimizer = Optimizer(llm_client=fake_llm, max_turns=3)
    result = optimizer.analyze(asset_id="asset-001")
    
    assert len(result.llm_turns) <= 3
    assert result.total_duration_s < 35  # Should not hit LLM timeout
```

---

## 4. Integration tests

### Ingest → Projector → Twin
```python
def test_ingest_to_twin_e2e(db_session, http_client):
    """POST telemetry → projector folds it → GET /twin sees it."""
    
    # POST telemetry
    response = http_client.post(
        "/assets/asset-001/telemetry",
        json={
            "metric_type": "temperature",
            "value": 75.3,
            "unit": "celsius",
            "timestamp": "2026-06-08T14:00:00Z"
        }
    )
    assert response.status_code == 202
    
    # Let projector process (200 ms poll + small delay)
    time.sleep(0.5)
    
    # GET /twin sees the update
    twin = http_client.get("/assets/asset-001/twin").json()
    assert twin['current_metrics']['temperature_c'] == 75.3
```

### Analysis scheduler coalescing
```python
def test_analysis_scheduler_coalesces(db_session, fake_llm, fake_simulator):
    """Multiple windows → one analysis while another runs."""
    
    scheduler = AnalysisScheduler(num_workers=1)
    
    # Mark asset dirty
    scheduler.mark_dirty("asset-001")
    
    # Start analysis (will take ~50 s)
    # (Use a controlled LLM that takes 5 s instead)
    scheduler.schedule_analysis()
    
    time.sleep(0.1)
    
    # Mark dirty again mid-analysis
    scheduler.mark_dirty("asset-001")
    
    # Should still have only one job in flight
    assert len(scheduler.in_flight) == 1
    
    # Wait for first analysis to complete
    time.sleep(6)
    
    # Should immediately re-queue (coalesced)
    assert len(scheduler.in_flight) == 1 or len(scheduler.dirty) == 1
```

---

## 5. System tests (load simulation)

### `cmd/loadgen` — 25 rps × 300 s

```python
def test_system_25rps_300s(system_under_test):
    """
    Load: 5 assets × 5 rps = 25 rps for 5 minutes
    Verify:
      - All telemetry appended (no 5xx)
      - Projector lag ≤ 100 ms
      - All analyses complete (≤ 50 s each)
      - No deadlocks or crashes
    """
    
    start_time = time.time()
    end_time = start_time + 300  # 5 minutes
    
    client = HTTPClient(system_under_test.base_url)
    errors = []
    
    def emit_telemetry():
        """Emit one reading per asset per second (5 rps total)."""
        asset_id = f"asset-{randint(1, 5)}"
        metric = choice(['temperature', 'humidity', 'airflow', 'vibration', 'power'])
        value = randint(10, 100)
        
        try:
            response = client.post(
                f"/assets/{asset_id}/telemetry",
                json={
                    "metric_type": metric,
                    "value": value,
                    "unit": units[metric],
                    "timestamp": datetime.utcnow().isoformat() + "Z"
                }
            )
            if response.status_code not in [202, 200]:
                errors.append(f"Status {response.status_code}")
        except Exception as e:
            errors.append(str(e))
    
    # Emit continuously for 5 minutes
    with concurrent.futures.ThreadPoolExecutor(max_workers=5) as executor:
        futures = []
        while time.time() < end_time:
            for _ in range(5):  # 5 concurrent emitters
                future = executor.submit(emit_telemetry)
                futures.append(future)
            time.sleep(0.2)  # Emit batch every 200 ms
        
        # Wait for all to complete
        concurrent.futures.wait(futures)
    
    # Verify results
    assert len(errors) == 0, f"Errors during load: {errors}"
    
    # Check projector lag
    cursor_status = client.get("/debug/projector_cursor").json()
    assert cursor_status['lag_vs_latest_event']['estimated_lag_ms'] < 100
    
    # Check that analyses ran
    for asset_id in ["asset-001", "asset-002", "asset-003", "asset-004", "asset-005"]:
        analyses = client.get(f"/assets/{asset_id}/analyses").json()
        assert len(analyses['analyses']) > 0, f"No analyses for {asset_id}"
        for analysis in analyses['analyses']:
            assert analysis['cycle_duration_seconds'] <= 55  # 50 s + overhead
```

---

## 6. SLO verification (CI gate)

| SLO | Target | Measurement | CI gate |
|-----|--------|-------------|---------|
| **Ingest latency (p99)** | < 50 ms | HTTP POST response time | Fail if > 100 ms |
| **Projector lag (steady)** | < 100 ms | `/debug/projector_cursor` | Fail if > 200 ms |
| **Analysis cycle time** | ≤ 50 s | (30 s LLM + 20 s sim) | Fail if > 55 s |
| **Analyses/min** | ≥ 1 per asset | (should see ~6 total in 5 min) | Fail if < 4 total |
| **No 5xx errors** | 0 | HTTP error rate | Fail if any |
| **Window fill time** | ~6 s | (30 points at 5 rps) | Verify in logs |
| **Memory usage (single process)** | < 500 MB | RSS | Warn if > 700 MB |

### CI test job
```yaml
# .github/workflows/test-phase1.yaml
name: Phase 1 Tests

on: [push, pull_request]

jobs:
  test:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:15
        env:
          POSTGRES_PASSWORD: test
    steps:
      - uses: actions/checkout@v3
      
      - name: Start system
        run: make run-phase1 &
      
      - name: Unit tests
        run: pytest tests/unit -v
      
      - name: Integration tests
        run: pytest tests/integration -v
      
      - name: Load test (25 rps × 300 s)
        run: pytest tests/load/test_25rps_300s.py -v
        timeout-minutes: 10
      
      - name: Verify SLOs
        run: python ci/verify_slos.py results.json
```

---

## 7. Operator & manual testing checklist

- [ ] **Ingest:** POST raw telemetry, verify 202 response, check event in DB.
- [ ] **Twin query:** GET /twin after telemetry, verify metrics are updated.
- [ ] **Projection lag:** POST continuously, check cursor doesn't lag > 100 ms.
- [ ] **Window fill:** Post 30 readings for an asset; verify twin.window_full becomes
  true.
- [ ] **Analysis trigger:** Watch analysis job auto-start when window fills.
- [ ] **LLM reasoning:** Check LLM calls (tool calls logged), verify turns ≤ 3.
- [ ] **Physics gate (pass):** Verify Approved action is dispatched.
- [ ] **Physics gate (fail):** Trigger rejection (e.g., force high power); verify
  Pending in action_commands.
- [ ] **Operator approval:** Reject a Pending action via API; verify status changes.
- [ ] **Crash recovery:** Kill process mid-analysis; restart, verify projector
  resumes and analysis restarts idempotently.
- [ ] **Replay:** POST /debug/replay; verify digital_twin_state is rebuilt from
  events.
- [ ] **Asset add/remove:** POST /assets to add asset-006, verify telemetry
  accepted; DELETE asset-006, verify telemetry for it is rejected.
- [ ] **React UI:** Watch analysis loop in real-time; verify UI updates every turn.

---

## 8. Test data factory

```python
class TestDataFactory:
    """Generate realistic test data."""
    
    @staticmethod
    def asset(asset_id="asset-001", type_="hvac-cooler"):
        return {
            "asset_id": asset_id,
            "type": type_,
            "location": "row-a"
        }
    
    @staticmethod
    def telemetry_event(asset_id, metric_type="temperature", value=75.3):
        return {
            "asset_id": asset_id,
            "metric_type": metric_type,
            "value": value,
            "unit": units[metric_type],
            "event_timestamp": datetime.utcnow().isoformat() + "Z"
        }
    
    @staticmethod
    def digital_twin_state(asset_id, metrics=None):
        if metrics is None:
            metrics = {
                "temperature": {"v": 75.3, "ts": "2026-06-08T14:00:00Z"},
                "humidity": {"v": 55, "ts": "2026-06-08T14:00:00Z"},
                ...
            }
        return {
            "asset_id": asset_id,
            "metrics": metrics,
            "last_updated": datetime.utcnow().isoformat() + "Z"
        }
    
    @staticmethod
    def analysis_result(asset_id, verdict="Approved"):
        return {
            "analysis_id": f"an-{uuid4()}",
            "asset_id": asset_id,
            "proposed_action": {
                "action_type": "set_airflow",
                "target_value": 8200,
                "rationale": "Test"
            },
            "physics_verdict": {
                "pass": verdict == "Approved",
                "confidence": 0.92
            },
            "verdict": {"status": verdict}
        }
```

---

## 9. Performance baselines (for Phase 2 regression testing)

| Metric | Phase 1 baseline | Phase 2 target |
|--------|------------------|----------------|
| Ingest 25 rps latency (p99) | 25 ms | < 50 ms (after Kafka hop) |
| Projector lag | 50 ms | < 200 ms (Kafka consumer lag) |
| Analysis cycle time | ~50 s | ~50 s (same loop) |
| System memory | 200 MB | 500 MB (Redis cache, more metrics) |
| Postgres queries/sec | ~100 | ~1000 (with cache hits) |

---

## 10. CI/CD gates

All PRs must:
1. Pass unit tests (100% coverage target for core logic).
2. Pass integration tests.
3. Pass load test (25 rps × 300 s) with SLO verification.
4. No new errors or warnings from linter / type checker.
5. Documentation updated (if API or architecture changes).

Merge to `main` → deploy to staging (manual approval) → production.
