package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"dcts/internal/domain"
)

// FoldBatch folds one batch of events into the twin atomically and returns the
// number of events processed plus any assets whose window just filled.
//
// Cursor advance + twin upsert share one transaction, so a crash can only leave the
// cursor behind the twin, never ahead — and the timestamp-guarded fold makes
// re-processing a no-op (docs/phase1/architecture.md §3).
func (s *Store) FoldBatch(ctx context.Context, batch, windowSize int) (int, []string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)

	var cursor int64
	if err := tx.QueryRow(ctx,
		`SELECT last_processed_event_id FROM projector_cursor WHERE id=1 FOR UPDATE`).
		Scan(&cursor); err != nil {
		return 0, nil, err
	}

	rows, err := tx.Query(ctx,
		`SELECT id, asset_id, metric_type, value::float8, event_timestamp
		 FROM events WHERE id>$1 ORDER BY id LIMIT $2`, cursor, batch)
	if err != nil {
		return 0, nil, err
	}
	type ev struct {
		id     int64
		asset  string
		metric string
		value  float64
		ts     time.Time
	}
	var evs []ev
	for rows.Next() {
		var e ev
		if err := rows.Scan(&e.id, &e.asset, &e.metric, &e.value, &e.ts); err != nil {
			rows.Close()
			return 0, nil, err
		}
		evs = append(evs, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if len(evs) == 0 {
		return 0, nil, tx.Commit(ctx)
	}

	// Load current state for the assets in this batch, locked for update.
	assetSet := map[string]bool{}
	for _, e := range evs {
		assetSet[e.asset] = true
	}
	ids := make([]string, 0, len(assetSet))
	for a := range assetSet {
		ids = append(ids, a)
	}
	type acc struct {
		metrics domain.StateMetrics
		points  int
		changed bool
		latest  time.Time
	}
	state := map[string]*acc{}
	trows, err := tx.Query(ctx,
		`SELECT asset_id, metrics, points_in_window FROM digital_twin_state
		 WHERE asset_id = ANY($1) FOR UPDATE`, ids)
	if err != nil {
		return 0, nil, err
	}
	for trows.Next() {
		var aid string
		var raw []byte
		var pts int
		if err := trows.Scan(&aid, &raw, &pts); err != nil {
			trows.Close()
			return 0, nil, err
		}
		m := domain.StateMetrics{}
		_ = json.Unmarshal(raw, &m)
		state[aid] = &acc{metrics: m, points: pts}
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return 0, nil, err
	}

	var maxID int64 = cursor
	for _, e := range evs {
		maxID = e.id
		st := state[e.asset]
		if st == nil { // asset has no twin row yet
			st = &acc{metrics: domain.StateMetrics{}}
			state[e.asset] = st
		}
		cur, ok := st.metrics[e.metric]
		// Timestamp-guarded fold: older events never overwrite newer ones.
		if !ok || e.ts.After(cur.TS) {
			st.metrics[e.metric] = domain.Cell{V: e.value, TS: e.ts}
			st.points++
			st.changed = true
			if e.ts.After(st.latest) {
				st.latest = e.ts
			}
		}
	}

	var newlyFull []string
	for aid, st := range state {
		if !st.changed {
			continue
		}
		full := st.points >= windowSize
		pointsAfter := st.points
		if full {
			pointsAfter = 0
			newlyFull = append(newlyFull, aid)
		}
		raw, _ := json.Marshal(st.metrics)
		if _, err := tx.Exec(ctx, `
			INSERT INTO digital_twin_state
			    (asset_id, metrics, last_updated, points_in_window, window_full, is_dirty)
			VALUES ($1,$2::jsonb,$3,$4,$5,$5)
			ON CONFLICT (asset_id) DO UPDATE SET
			    metrics = EXCLUDED.metrics,
			    last_updated = EXCLUDED.last_updated,
			    points_in_window = EXCLUDED.points_in_window,
			    window_full = digital_twin_state.window_full OR EXCLUDED.window_full,
			    is_dirty = digital_twin_state.is_dirty OR EXCLUDED.is_dirty,
			    updated_at = NOW()`,
			aid, raw, st.latest, pointsAfter, full); err != nil {
			return 0, nil, err
		}
	}

	if _, err := tx.Exec(ctx,
		`UPDATE projector_cursor SET last_processed_event_id=$1, updated_at=NOW() WHERE id=1`,
		maxID); err != nil {
		return 0, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return len(evs), newlyFull, nil
}

// ResetProjection clears the read model and rewinds the cursor for a replay.
func (s *Store) ResetProjection(ctx context.Context, fromEventID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE digital_twin_state SET metrics='{}'::jsonb, points_in_window=0,
			 window_full=false, is_dirty=false, last_updated=NOW(), updated_at=NOW()`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`UPDATE projector_cursor SET last_processed_event_id=$1 WHERE id=1`, fromEventID)
		return err
	})
}

// ClearDirty marks an asset's analysis settled in the read model.
func (s *Store) ClearDirty(ctx context.Context, assetID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE digital_twin_state SET is_dirty=false, window_full=false, updated_at=NOW()
		 WHERE asset_id=$1`, assetID)
	return err
}
