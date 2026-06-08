# Code / Control Flow

> Part of the [DCTS design](../DESIGN.md). Sequence/flow diagrams for the six paths
> that matter. These describe control flow — **not source code**.

---

## Flow A — Telemetry ingest (the 1000 req/sec path)

```
loadgen ─POST /assets/{id}/telemetry (batch)─▶ Ingest
   Ingest: validate metric types
         ─▶ Producer.Send(telemetry.events, key=asset_id, [events])
   Kafka : append to partition = hash(asset_id) ─▶ ack
   Ingest ─▶ 202 Accepted
```

Projection is **asynchronous** — the `202` returns as soon as Kafka acks the produce.
Write latency is decoupled from projection latency, which is what lets ingest absorb
the firehose. Batching N readings per request amortizes the round trip.

---

## Flow B — Projection (Kafka consumer → twin)

```
Projector (consumer group) ─poll─▶ batch of records
                                   (ordered within each asset's partition)
   for each event:
     idempotent fold:  SET metric = value  IF event.ts > stored.ts     ← timestamp-guarded last-value
     upsert digital_twin_state (Postgres)
     DEL twin:{asset_id} (Redis)                                       ← invalidate, never write-through
     if metric breaches asset's safe-limit:  Coalescer.Flag(asset_id)
   commit offsets
```

**Idempotency is mandatory.** Delivery is at-least-once (a crash after the upsert but
before the offset commit redelivers the event), and replay reprocesses everything.
The timestamp-guarded last-value fold makes reprocessing a **no-op** — applying the
same event twice yields identical state, and a stale redelivery never overwrites a
newer value. This is exactly what makes the byte-identical rebuild (Flow F) hold.

---

## Flow C — AI analysis trigger (decoupled, bounded)

```
event-driven:  Projector breach ─▶ Coalescer.Flag(asset)
                                    per-asset dirty SET  (dedup + debounce)
                                          │ worker pool
                                          ▼
                                    Optimizer.Analyze(asset)   → ReAct loop (Flow D)

periodic:      Sweep (every Ns) ─▶ scan twins outside nominal band ─▶ Coalescer.Flag(asset)
```

The **coalescer** is the cost governor: a flapping or continuously-breaching asset is
collapsed into **one in-flight analysis per asset**, so LLM call volume tracks the
number of *distinct anomalous assets*, not the event rate. The **sweep** is the
safety net for slow drift that never trips a hard threshold. See
[llm-react.md](llm-react.md) for the decoupling math.

---

## Flow D — ReAct optimization loop (one `Analyze`)

```
 Coalescer        Agent              Mistral            Tools                 Gate (Validation+Actuation)
   │ Analyze(X)     │                   │                  │                          │
   ├───────────────▶│ chat(msgs,tools)  │                  │                          │
   │                ├──────────────────▶│  ⟵ get_twin_state │                          │
   │                │  exec tool ────────────────────────▶ │ read twin                │
   │                │  observe(state) ◀──────────────────── │                          │
   │                ├──────────────────▶│  (reason)        │                          │
   │                │  ⟵ propose_action  │                  │                          │
   │                │  exec ─────────────────────────────────────────────────────────▶ Decide()
   │                │                    │                  │   pass → Approved+dispatch│
   │                │  observe(verdict) ◀──────────────────────────────────────────────┤ fail → Pending+operator
   │                ├──────────────────▶│  (reason: done)  │                          │
   │                │  finish=stop ◀─────┤                  │                          │
   │◀───────────────┤ done              │                  │                          │
```

The loop is **bounded** (a max-iteration cap). Each iteration: the model **reasons**,
emits a tool call (**act**), the tool runs and its result is appended as the
**observation**. Full detail in [llm-react.md](llm-react.md).

---

## Flow E — Actuation gate (invoked by the `propose_action` tool)

```
proposal ─▶ Validation.Decide(model, proposal, twin_state)        ← pure, deterministic
   PASS → persist ActionCommand{status = Approved}
        → dispatch(stub) to the asset adapter
        → return "approved + dispatched"                          ← becomes the ReAct Observation
   FAIL → persist ActionCommand{status = Pending}
        → OperatorNotifier.Escalate(...)                          ← a human enters only on failure
        → training_data.insert(proposal, state, reason)          ← "train the AI"
        → return failure reason                                   ← Observation; the agent re-reasons
```

The gate is the **safety boundary**: physics is the fast autonomous path (pass →
auto-dispatch); a human is involved only on rejection, and the rejection reason both
closes the ReAct loop and is captured as labeled training data. Only **Approved**
commands dispatch, so actuation stays event-sourced and auditable.

---

## Flow F — Replay / rebuild (the Event Sourcing guarantee)

```
cmd/replay:
   pause projector consumer group
   ─▶ TRUNCATE digital_twin_state  +  FLUSH Redis
   ─▶ seek consumer group to EARLIEST offset
   ─▶ reprocess all events (idempotent fold, Flow B)
   ─▶ digital_twin_state rebuilt BYTE-IDENTICAL
   ─▶ resume
```

Because the read model is *derived* and the fold is *idempotent*, the log can always
regenerate the twin. This is the headline ES property and the integration test that
guards the projector (see [testing.md](testing.md) L2).
