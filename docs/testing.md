# Test Engineering Architecture

> Part of the [DCTS design](../DESIGN.md). The layered test strategy, the 1000 req/sec
> simulation, the proof that the AI scales independently of load, and the SLOs. No
> application code.

---

## 1. The pyramid

Each layer owns failures the layer below cannot see. Everything keys off two seams
that make the system testable: the **`LLMClient` interface** (fake the model) and
**dependency-inverted infra interfaces** (fake or containerize Kafka/Postgres/Redis).

```
 L5  Chaos / resilience       broker loss, consumer crash+rebalance, Mistral 5xx, Redis down   (nightly)
 L4  Load / performance       loadgen 1000/s → SLOs: ingest p99, consumer lag, llm_calls≪events (nightly / on-demand)
 L3  Contract                 event-schema & tool-schema compatibility                          (CI per-PR)
 L2  Component / integration  testcontainers: Kafka(Redpanda)+Postgres+Redis — real seams       (CI per-PR)
 L1  Unit                     pure logic, fakes only, milliseconds                              (CI per-PR, always)
 L0  Static                   go vet, golangci-lint, migration/SQL lint                         (CI per-PR, always)
```

---

## 2. L1 — Unit (no infra, deterministic, milliseconds)

| Target | What it proves |
|--------|----------------|
| `validation.Decide` | table tests: in-limits → approve, over-limit → reject, exact boundaries. It is pure, so this is total and trivial. |
| **Projector fold idempotency** | apply same event twice → identical state; out-of-order events → latest-timestamp wins. Guards the rebuild guarantee. |
| **Coalescer debounce** | fire `Flag(asset)` N times within a window → assert exactly **one** `Analyze` call. |
| **ReAct loop** | `FakeLLMClient` scripts tool-call sequences; `OperatorSpy` records escalations. Assert: in-limits → `Approved`+dispatch; over-limit → `Pending`+operator+training datum+reason-as-Observation; iteration cap respected; malformed tool args → error Observation, agent recovers. |
| **Mistral mapping** | an `httptest` server returns canned chat-completions JSON; assert request/response (de)serialization and tool-call parsing. **No real network.** |

---

## 3. L2 — Component / Integration (testcontainers-go: Redpanda + Postgres + Redis)

| Scenario | Assertion |
|----------|-----------|
| **Write → read path** | produce to `telemetry.events` → projector → twin upsert → Redis `DEL` → `GET /twin` returns the derived metrics |
| **Rebuild proof** | run [code-flow.md](code-flow.md) Flow F → resulting `digital_twin_state` is **byte-identical** (golden compare) — the headline ES guarantee |
| **At-least-once + idempotency** | kill the projector mid-batch (before offset commit) → restart → reprocess → state identical (no double-count) |
| **Rebalance** | run 2 consumers, force partition reassignment → no lost or duplicated *effect* (idempotent fold absorbs redelivery) |

Redpanda is a drop-in Kafka API used in tests for fast, single-binary startup.

---

## 4. L3 — Contract

- **Event schema** — producer and consumer share a versioned schema (JSON Schema, or
  Avro + a registry). Test forward-compatibility: the consumer **tolerates an added
  optional field**, and rejects incompatible field drops.
- **Tool schema** — snapshot the four tools' JSON Schemas (see
  [llm-react.md](llm-react.md) §4). A change is a reviewed **contract change for the
  LLM**, because it alters what the model is told it can do.

---

## 5. L4 — Load / Performance → `cmd/loadgen`

A purpose-built Go generator (over k6/vegeta — it injects *physics-violating
anomalies* that exercise the AI path, not just raw HTTP).

```
loadgen -rate=1000 -assets=200 -batch=10 -workers=32 -duration=60s -anomaly=0.02 -target=…
```
```
 rate.Limiter(1000/s) ──token bucket──▶ 32 worker goroutines
                                          for { limiter.Wait(); POST batch }
 per-asset signal:  baseline + gaussian noise + slow drift
 2% of assets ramped PAST ValidationModel safe limits ──▶ forces the AI to react
 measures: throughput, ingest p50/p95/p99, error rate ; polls GET /stats
```

- `-rate` = **readings/sec**. `-batch=10` ⇒ ~100 HTTP req/s carrying 1000 readings/s;
  `-batch=1` ⇒ 1000 HTTP req/s. Either way ingest just **produces to Kafka** and
  returns `202` — Kafka, not Postgres, absorbs the firehose.
- Anomaly injection is what makes the load test exercise the *AI*, not just ingest:
  ~2% of assets are driven past their safe limits, so the optimizer must react.

---

## 6. How the AI keeps up under load (the proof)

The 1000/sec firehose does **not** become 1000 LLM calls/sec — CQRS puts the
optimizer on the read side and the coalescer caps invocations
([llm-react.md](llm-react.md) §7):

```
200 assets × 2% anomalous            = ~4 breaching assets
× 50 readings/s each                 = 200 breach signals/s  ── coalescer ──▶
debounce 30s, 1 analysis/asset       = ~4 analyses / 30s ≈ 8 analyses/min
                                          vs  60 000 events/min
                ⇒ llm_calls ~4 orders of magnitude below events ingested
```

The single number that proves it: **`llm_calls_total ≪ events_ingested_total`**.

---

## 7. L5 — Chaos / Resilience

| Fault injected | Expected behavior |
|----------------|-------------------|
| Broker partition / restart | ingest backpressures or buffers; the consumer resumes from its committed offset; no data loss |
| **Mistral timeout / 5xx** | ReAct retries with backoff; on exhaustion the asset stays flagged for the next sweep (no crash) |
| **Redis down** | cache-aside degrades to Postgres reads — correctness preserved, latency up |
| Projector crash mid-batch | redelivery + idempotent fold → state converges identically |

---

## 8. SLOs / pass-fail criteria (read live from `GET /stats`)

| Signal | Meaning | Pass condition |
|--------|---------|----------------|
| ingest throughput, p99 latency | write path | ≥ 1000/s; p99 low (a `202` is just a Kafka produce) |
| **consumer lag** (per partition) | projector keeping up *(replaces outbox lag)* | bounded / trends to ~0 |
| `events_ingested` vs `llm_calls` | AI decoupling | **`llm_calls ≪ events_ingested`** |
| commands{Approved, Pending, Rejected} | gate behavior | each injected anomaly → a command within a latency bound |
| projection lag (event.ts → twin.last_updated) | freshness | within SLO |

If consumer lag climbs monotonically → the projector is the bottleneck → add
consumers (≤ partition count) or increase partitions.

---

## 9. Harness & CI

- **Fakes:** `FakeLLMClient` (scripts tool-call sequences), `OperatorSpy` (records
  escalations), in-memory producer/consumer for L1.
- **Golden files** for the replay byte-identical assertion.
- **`/stats` scraping** drives the L4 SLO assertions.
- **CI stages:** **L0 + L1 on every PR** (fast) → **L2 on PR** (containers) →
  **L3 on PR** → **L4 / L5 nightly or on-demand**.
