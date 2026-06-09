# Phase 1 Test Tools

Simple utilities to test the Phase 1 backend with telemetry data.

---

## `test_data_generator.py` — Send N assets data

A Python script that:
- Registers N assets with the backend
- Sends telemetry data at a configurable rate (RPS)
- Reports success/error rates and actual throughput

### Installation

No external dependencies (uses only `urllib`, `json`, `random`, `time`).

```bash
cd /Users/rwk3030/dev/dcts
python3 test_tools/test_data_generator.py --help
```

### Usage

**Basic (5 assets, 60 seconds, 25 rps):**
```bash
python3 test_tools/test_data_generator.py
```

**Custom parameters:**
```bash
python3 test_tools/test_data_generator.py \
  --assets 5 \
  --duration 300 \
  --rps 25 \
  --base-url http://localhost:8080 \
  --verify
```

**Options:**
- `--assets N` — Number of assets to create (default: 5)
- `--duration SECONDS` — How long to run (default: 60)
- `--rps N` — Target requests per second (default: 25)
- `--base-url URL` — Backend URL (default: http://localhost:8080)
- `--no-register` — Skip asset registration (assume they exist)
- `--verify` — Verify backend state after test completes

### Output

```
============================================================
Phase 1 Test Data Generator
============================================================
Backend URL:  http://localhost:8080
Assets:       5
Duration:     60 seconds
Target RPS:   25
============================================================

Registering 5 assets...
  ✓ asset-001 registered
  ✓ asset-002 registered
  ✓ asset-003 registered
  ✓ asset-004 registered
  ✓ asset-005 registered

Emitting telemetry (25 rps for 60s)...

============================================================
Test Summary
============================================================
Duration:       60.05 seconds
Sent:           1505 telemetry readings
Errors:         0
Actual RPS:     25.05
Success rate:   100.0%
============================================================

Verifying backend state...
  ✓ 5 assets in backend
  ✓ asset-001: 72.45°C
  ✓ asset-002: 68.92°C
  ✓ asset-003: 75.31°C
```

---

## `run_test.sh` — Quick test runner

Bash wrapper for easy testing.

```bash
# Default: 5 assets, 60 seconds, 25 rps
bash test_tools/run_test.sh

# Custom: 10 assets, 5 minutes, 50 rps
bash test_tools/run_test.sh 10 300 50

# Custom URL
bash test_tools/run_test.sh 5 60 25 http://dcts.example.com
```

---

## Common test scenarios

### Scenario 1: Quick smoke test
```bash
python3 test_tools/test_data_generator.py \
  --assets 5 \
  --duration 30 \
  --rps 10 \
  --verify
```
✓ Creates 5 assets, sends 300 readings in 30 seconds, verifies backend.

### Scenario 2: Phase 1 design test (25 rps)
```bash
python3 test_tools/test_data_generator.py \
  --assets 5 \
  --duration 300 \
  --rps 25 \
  --verify
```
✓ Matches Phase 1 spec: 5 assets, 25 rps for 5 minutes, ~1500 readings.

### Scenario 3: Scale test (more assets)
```bash
python3 test_tools/test_data_generator.py \
  --assets 20 \
  --duration 60 \
  --rps 100 \
  --verify
```
✓ Test scaling: 20 assets, 100 rps.

### Scenario 4: Stress test (high rate)
```bash
python3 test_tools/test_data_generator.py \
  --assets 5 \
  --duration 180 \
  --rps 200 \
  --verify
```
✓ Test backend limits: 5 assets, 200 rps for 3 minutes.

### Scenario 5: No re-registration (existing assets)
```bash
# First run: registers assets
python3 test_tools/test_data_generator.py --assets 5 --duration 60

# Second run: reuses existing assets
python3 test_tools/test_data_generator.py --assets 5 --duration 60 --no-register
```

---

## Expected behavior

### During test
- Each iteration: sends 1–5 telemetry readings (batch)
- Each reading: 1 of 5 metrics (temperature, humidity, airflow, vibration, power)
- Each asset: selected randomly from the N assets
- Timestamp: current UTC time (ISO 8601)

### After test
- Summary shows: duration, total sent, errors, actual RPS
- If `--verify`: queries `/assets` and `/twin` endpoints
- Success: all assets have updated metrics

---

## Troubleshooting

### Connection refused
```
Error: urllib.error.URLError: [Errno 111] Connection refused
```
→ Backend is not running. Start it first:
```bash
# In another terminal
cd /Users/rwk3030/dev/dcts
make run-phase1  # or your start command
```

### Assets already exist
```
Error: Asset ID 'asset-001' already registered
```
→ Either:
- Delete assets first: `DELETE FROM assets WHERE asset_id LIKE 'asset-%';`
- Use `--no-register` flag and manually register first
- Use different asset names

### High error rate
```
Success rate: 50.0%
```
→ Backend might be slow or overloaded. Check:
- Backend logs
- Database connection status
- CPU/memory usage
- Reduce `--rps` and try again

### Verification fails
```
Error verifying: status 404
```
→ Assets may not be in database yet. Give projector time (~1s) before verifying.

---

## Next steps

Once test tool works:
1. **Run baseline:** `python3 test_tools/test_data_generator.py --verify`
2. **Verify SLOs:** Check ingest latency, projector lag, analysis cycle time
3. **Scale up:** Test with 20+ assets
4. **Monitor:** Watch backend logs for errors or anomalies

See [../docs/phase1/testing.md](../docs/phase1/testing.md) for full test strategy.
