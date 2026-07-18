# Design System — DCTS React Dashboard

## 1. Visual Theme
- **Mode:** Dark, data-center operations aesthetic.
- **Background:** Deep slate (`#0F172A`) with subtle grid lines.
- **Primary accent:** Electric blue (`#3B82F6`) — used for Approved states, active
  indicators, links.
- **Warning accent:** Amber (`#F59E0B`) — Pending actions awaiting operator review.
- **Danger accent:** Rose (`#F43F5E`) — Rejected / physics gate failures.
- **Neutral:** Slate gray family (`#64748B`, `#94A3B8`, `#CBD5E1`).

## 2. Typography
- **Font:** `'Inter'` (Google Fonts) for all UI text.
- **Monospace:** `'JetBrains Mono'` for metric readouts, JSON payloads, timestamps.
- **Panel headings:** 12px uppercase, letter-spacing 0.08em.
- **Metric values:** 24–32px bold `JetBrains Mono`.

## 3. Key UI Panels

### Asset Dashboard (main view)
- Grid of asset cards (5 cards for Phase 1).
- Each card shows: asset ID, type, location, latest metrics (T / RH / Airflow / Vibration / Power).
- Color-coded status dot: green (nominal), amber (analysis running), red (pending operator).
- Click a card → expand to the analysis detail panel.

### ReAct Analysis Panel (per asset)
- Shows live analysis cycle progress:
  ```
  [1] Observe    — DONE ✓
  [2] Reason     — IN PROGRESS ⏳ (turn 2/3, ~15 s)
  [3] Act        — pending
  [4] Verdict    — pending
  ```
- Tool call log below the cycle steps (scrollable).
- Final verdict badge: `APPROVED ✓` (blue) / `PENDING ⚠` (amber) / `REJECTED ✗` (red).

### Operator Review Queue
- Table: command_id | asset | proposed action | rationale | physics reason | created_at.
- Row actions: `Approve` (blue button) | `Reject` (ghost button with reason modal).
- Badge counter in the top nav showing pending count.

### Projector Health Bar
- Sticky bottom bar showing: `Projector cursor: #12345 | Lag: 2 events (~40 ms)`.
- Turns amber if lag > 500 ms, red if lag > 2000 ms.

## 4. Interaction States
- **Asset card hover:** subtle border glow (1px solid `#3B82F6` at 50% opacity).
- **Cycle step — active:** pulsing blue dot animation (CSS keyframes).
- **Cycle step — done:** static green checkmark.
- **Verdict — Approved:** full-width blue banner, 500 ms fade-in.
- **Verdict — Pending:** amber banner, flashing attention indicator.

## 5. API Polling
- Dashboard cards: poll `GET /twins` every 5 s.
- Analysis panel: poll `GET /assets/{id}/twin?include_last_analysis=true` every 2 s
  during active analysis, 10 s otherwise.
- Operator queue: poll `GET /action_commands?status=Pending` every 10 s.
