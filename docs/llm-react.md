# The LLM Optimizer — ReAct

> Part of the [DCTS design](../DESIGN.md). How the AI optimizer uses the **ReAct
> (Reason → Act → Observe)** pattern to propose actuation, gated by deterministic
> physics. Tool schemas are specifications (data), not application code.

---

## 1. Why ReAct, and the division of labor

`ActionCommand.proposed_by: AI_Optimizer` from the ER diagram is realized as an
**agent**: it observes the digital twin, reasons about it, and acts by proposing an
actuation. It does **not** control hardware directly. A deterministic
`ValidationModel` (physics safe-limits) is the gate.

> **The LLM proposes, physics validates, only approved actions dispatch.**

ReAct fits perfectly: the model **Reasons** over twin state, **Acts** via a
`propose_action` tool, and **Observes** the gate's verdict — which feeds the next
reasoning step. The gate's decision *is* the observation.

---

## 2. Provider seam — Mistral behind `LLMClient`

Provider is **Mistral** (`POST /v1/chat/completions`, function calling), default
model `mistral-large-latest` (config: `MISTRAL_MODEL`, key `MISTRAL_API_KEY`). It
sits behind an **`LLMClient` interface** so:

- the ReAct loop is **provider-agnostic** (swap Mistral → anything by reimplementing
  one interface),
- tests run with a **`FakeLLMClient`** that scripts tool-call sequences — **no
  network** (see [testing.md](testing.md) L1).

```
LLMClient.Chat(model, messages, tools) → { assistant_message, tool_calls, finish_reason }
```

The Mistral adapter maps this to/from the chat-completions JSON: assistant messages
may carry `tool_calls`; tool results are sent back as `role:"tool"` messages with a
`tool_call_id`; the loop ends when `finish_reason != "tool_calls"`.

---

## 3. The bounded loop

We use a **manual tool-call loop**, not an automatic tool-runner — because we must
**intercept** the proposed action to run the gate and audit it.

```
msgs = [ system(role, safe-limit policy),
         user("optimize asset X for PUE while respecting safe limits") ]

loop  (bounded — e.g. ≤ 6 iterations):
    resp = LLMClient.Chat(model, msgs, tools)            # REASON
    append resp.assistant_message to msgs
    if resp.finish_reason != "tool_calls":  break        # agent is done
    for tc in resp.tool_calls:                            # ACT
        result = dispatch(tc.name, tc.arguments_json)     #   run the tool
        append {role:"tool", tool_call_id:tc.id, content:result} to msgs   # OBSERVE
```

- **Bounded** by a max-iteration cap → no runaway loops / cost.
- **Stateless across assets** — one `Analyze(asset)` is one independent conversation.

---

## 4. The four tools (dedicated functions, never a shell/exec tool)

Actuation is hard-to-reverse and must be gated & audited, so the agent gets narrow,
purpose-built tools — three **Observe**, one **Act**.

| Tool | Kind | Effect |
|------|------|--------|
| `get_twin_state` | Observe | current `DigitalTwinState` for an asset |
| `get_recent_telemetry` | Observe | recent raw events for a metric/window |
| `get_validation_model` | Observe | physics safe-limits / constants |
| `propose_action` | **Act** | runs the **gate** (Flow E); returns approve+dispatch *or* reject-reason |

**Tool JSON schemas** (the contract advertised to the model — snapshot-tested, see
[testing.md](testing.md) L3):

```json
{
  "name": "get_twin_state",
  "description": "Return the current derived DigitalTwinState (latest value per metric) for an asset.",
  "parameters": {
    "type": "object",
    "properties": { "asset_id": { "type": "string", "description": "Target asset UUID." } },
    "required": ["asset_id"]
  }
}
```
```json
{
  "name": "get_recent_telemetry",
  "description": "Return recent raw telemetry readings for one metric over a time window.",
  "parameters": {
    "type": "object",
    "properties": {
      "asset_id": { "type": "string" },
      "metric":   { "type": "string", "enum": ["Temperature","Humidity","Airflow","Vibration","Power_kW"] },
      "window":   { "type": "string", "description": "Lookback, e.g. '5m', '1h'." }
    },
    "required": ["asset_id", "metric"]
  }
}
```
```json
{
  "name": "get_validation_model",
  "description": "Return the active physics ValidationModel (safe limits and constants) for an asset.",
  "parameters": {
    "type": "object",
    "properties": { "asset_id": { "type": "string" } },
    "required": ["asset_id"]
  }
}
```
```json
{
  "name": "propose_action",
  "description": "Propose an actuation. It is NOT executed directly: it is validated against the physics gate. Returns whether it was approved and dispatched, or rejected with the reason.",
  "parameters": {
    "type": "object",
    "properties": {
      "asset_id":     { "type": "string" },
      "target_state": { "type": "string", "enum": ["Set_Temp","Fan_Speed_%","Valve_Open_%","ShutDown"] },
      "value":        { "type": "number", "description": "Setpoint for the target_state (omit for ShutDown)." },
      "rationale":    { "type": "string", "description": "Why this action; cite the metrics observed." }
    },
    "required": ["asset_id", "target_state", "rationale"]
  }
}
```

---

## 5. The gate IS the Observation

`propose_action` never touches hardware. It calls the pure `Validation.Decide`
function and applies the dispatch gate ([code-flow.md](code-flow.md) Flow E):

- **Pass →** persist `Approved`, dispatch, return `"approved + dispatched"`.
- **Fail →** persist `Pending`, escalate to an operator, record a training datum, and
  **return the failure reason**.

That return value is appended to the conversation as the tool result — i.e. the
**Observation**. On a rejection the agent **re-reasons** with the physics reason in
context (in-loop "training"), and the rejected `(proposal, state, reason)` is also
persisted for later few-shot / fine-tuning. A human enters only on failure.

---

## 6. Error & resilience handling

| Situation | Behavior |
|-----------|----------|
| Malformed tool arguments | tool returns an error string as the Observation; the agent recovers and retries |
| Mistral timeout / 5xx | retry with backoff; on exhaustion, leave the asset flagged so the next sweep retries (no crash) |
| Iteration cap reached | stop; if no action was approved, the asset remains flagged for re-analysis |
| Unknown tool name | tool dispatcher returns an error Observation (defensive) |

---

## 7. Why LLM cost is decoupled from load

The 1000 req/sec firehose does **not** become 1000 LLM calls/sec. CQRS puts the
optimizer on the **read** side (it reads the derived twin, not the raw stream), and
the **coalescer** caps invocations.

```
1000 readings/s ─▶ Kafka ─▶ projector ─▶ twin ─┬─ breach? ─▶ Coalescer.Flag(asset)
                                                │             per-asset dirty SET (dedup + debounce)
                              periodic Sweep ───┘  every Ns ─▶ Flag        │ worker pool
                                                                           ▼ Optimizer.Analyze(asset)
```

**Decoupling math:**
```
200 assets × 2% anomalous            = ~4 breaching assets
× 50 readings/s each                 = 200 breach signals/s  ── coalescer ──▶
debounce 30s, 1 analysis/asset       = ~4 analyses / 30s ≈ 8 analyses/min
                                          vs  60 000 events/min
                ⇒ llm_calls ~4 orders of magnitude below events ingested
```

LLM cost tracks the number of **distinct anomalous assets**, independent of ingest
rate. The proof metric is **`llm_calls_total ≪ events_ingested_total`** on
`GET /stats` (see [testing.md](testing.md) §SLOs).
