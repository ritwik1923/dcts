// Package store is the only place SQL lives. It separates the write path (events,
// the source of truth) from the read path (digital_twin_state), making CQRS explicit.
// The transactional fold is implemented once here and reused by both the live
// projector and replay (DRY).
package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"dcts/internal/domain"
)

//go:embed schema.sql
var schemaSQL string

type Store struct{ pool *pgxpool.Pool }

func New(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Init(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, schemaSQL)
	return err
}

func (s *Store) Close() { s.pool.Close() }

// --- assets ---------------------------------------------------------------

func (s *Store) CreateAsset(ctx context.Context, a domain.Asset) error {
	meta, _ := json.Marshal(a.Metadata)
	_, err := s.pool.Exec(ctx,
		`INSERT INTO assets (asset_id, type, location, metadata) VALUES ($1,$2,$3,$4)`,
		a.ID, a.Type, a.Location, meta)
	if err != nil {
		return err
	}
	// Seed an empty twin so reads work before the first fold.
	_, err = s.pool.Exec(ctx,
		`INSERT INTO digital_twin_state (asset_id, metrics, last_updated)
		 VALUES ($1, '{}'::jsonb, NOW()) ON CONFLICT (asset_id) DO NOTHING`, a.ID)
	return err
}

func (s *Store) GetAsset(ctx context.Context, id string) (*domain.Asset, error) {
	var a domain.Asset
	var meta []byte
	err := s.pool.QueryRow(ctx,
		`SELECT asset_id, type, location, metadata FROM assets WHERE asset_id=$1`, id).
		Scan(&a.ID, &a.Type, &a.Location, &meta)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(meta, &a.Metadata)
	return &a, nil
}

func (s *Store) ListAssets(ctx context.Context) ([]domain.Asset, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT asset_id, type, location, metadata FROM assets ORDER BY asset_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Asset
	for rows.Next() {
		var a domain.Asset
		var meta []byte
		if err := rows.Scan(&a.ID, &a.Type, &a.Location, &meta); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(meta, &a.Metadata)
		out = append(out, a)
	}
	return out, rows.Err()
}

// DeleteAsset removes an asset and everything that references it, in one transaction.
// events/action_commands/training_data have non-cascading FKs (the log is normally
// an audit trail), so a UI "delete server" must clear them explicitly.
func (s *Store) DeleteAsset(ctx context.Context, id string) (bool, error) {
	var deleted bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM training_data WHERE asset_id=$1`,
			`DELETE FROM action_commands WHERE asset_id=$1`,
			`DELETE FROM events WHERE asset_id=$1`,
			`DELETE FROM physics_models WHERE asset_id=$1`,
			`DELETE FROM resource_edges WHERE target_asset_id=$1 OR supply_asset_id=$1`,
			`DELETE FROM digital_twin_state WHERE asset_id=$1`,
		} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `DELETE FROM assets WHERE asset_id=$1`, id)
		deleted = tag.RowsAffected() > 0
		return err
	})
	return deleted, err
}

// --- events (write path) --------------------------------------------------

func (s *Store) AppendEvent(ctx context.Context, e domain.Event) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO events (asset_id, metric_type, value, unit, trace_id, event_timestamp)
		 VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`,
		e.AssetID, e.MetricType, e.Value, e.Unit, e.TraceID, e.EventTS).Scan(&id)
	return id, err
}

func (s *Store) MaxEventID(ctx context.Context) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(MAX(id),0) FROM events`).Scan(&id)
	return id, err
}

func (s *Store) CountAssets(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM assets`).Scan(&n)
	return n, err
}

func (s *Store) Cursor(ctx context.Context) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`SELECT last_processed_event_id FROM projector_cursor WHERE id=1`).Scan(&id)
	return id, err
}

// --- physics models -------------------------------------------------------

func (s *Store) Constraints(ctx context.Context, assetID, assetType string) (domain.Constraints, error) {
	var c domain.Constraints
	err := s.pool.QueryRow(ctx, `
		SELECT temp_max_c::float8, temp_min_c::float8, humidity_max_pct::float8,
		       power_max_kw::float8, airflow_max_m3_h::float8,
		       cooling_rate_per_minute::float8, vibration_threshold_hz::float8,
		       pue_target::float8,
		       COALESCE(water_capacity_l_min,60)::float8, COALESCE(power_capacity_w,5000)::float8
		FROM physics_models
		WHERE asset_id=$1 OR (asset_id IS NULL AND asset_type=$2)
		ORDER BY asset_id DESC NULLS LAST LIMIT 1`, assetID, assetType).
		Scan(&c.TempMaxC, &c.TempMinC, &c.HumidityMaxPct, &c.PowerMaxKW,
			&c.AirflowMaxM3H, &c.CoolingRate, &c.VibrationMaxHz, &c.PUETarget,
			&c.WaterCapacityLMin, &c.PowerCapacityW)
	if err == pgx.ErrNoRows {
		return domain.Constraints{TempMaxC: 78, TempMinC: 10, HumidityMaxPct: 70,
			PowerMaxKW: 6, AirflowMaxM3H: 12000, CoolingRate: 0.5,
			VibrationMaxHz: 200, PUETarget: 1.8,
			WaterCapacityLMin: 60, PowerCapacityW: 5000}, nil
	}
	return c, err
}

// --- twin (read path) -----------------------------------------------------

type Twin struct {
	AssetID        string
	Type           string
	Location       string
	Metrics        domain.StateMetrics
	LastUpdated    time.Time
	PointsInWindow int
	WindowFull     bool
	IsDirty        bool
	LastAnalysisID *string
}

func (s *Store) GetTwin(ctx context.Context, id string) (*Twin, error) {
	t := Twin{}
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT t.asset_id, a.type, a.location, t.metrics, t.last_updated,
		       t.points_in_window, t.window_full, t.is_dirty, t.last_analysis_id
		FROM digital_twin_state t JOIN assets a ON a.asset_id=t.asset_id
		WHERE t.asset_id=$1`, id).
		Scan(&t.AssetID, &t.Type, &t.Location, &raw, &t.LastUpdated,
			&t.PointsInWindow, &t.WindowFull, &t.IsDirty, &t.LastAnalysisID)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &t.Metrics)
	return &t, nil
}

func (s *Store) ListTwins(ctx context.Context, onlyDirty bool) ([]Twin, error) {
	q := `SELECT t.asset_id, a.type, a.location, t.metrics, t.last_updated,
	             t.points_in_window, t.window_full, t.is_dirty, t.last_analysis_id
	      FROM digital_twin_state t JOIN assets a ON a.asset_id=t.asset_id`
	if onlyDirty {
		q += ` WHERE t.is_dirty`
	}
	q += ` ORDER BY t.asset_id`
	rows, err := s.pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Twin
	for rows.Next() {
		var t Twin
		var raw []byte
		if err := rows.Scan(&t.AssetID, &t.Type, &t.Location, &raw, &t.LastUpdated,
			&t.PointsInWindow, &t.WindowFull, &t.IsDirty, &t.LastAnalysisID); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &t.Metrics)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) History(ctx context.Context, id string, lookbackMin, limit int) ([]map[string]any, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT metric_type, value::float8, event_timestamp FROM events
		WHERE asset_id=$1 AND event_timestamp > NOW() - ($2 || ' minutes')::interval
		ORDER BY event_timestamp DESC LIMIT $3`, id, fmt.Sprint(lookbackMin), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var mt string
		var v float64
		var ts time.Time
		if err := rows.Scan(&mt, &v, &ts); err != nil {
			return nil, err
		}
		point := map[string]any{"timestamp": ts}
		for _, def := range domain.Metrics {
			if def.Type == mt {
				point[def.APIKey] = v
			}
		}
		out = append(out, point)
	}
	return out, rows.Err()
}

// LoadAssetState assembles the optimizer's Observe input (twin + constraints + the
// resource graph, so a target asset's analysis can reason over its supply nodes).
func (s *Store) LoadAssetState(ctx context.Context, id string) (*domain.AssetState, error) {
	t, err := s.GetTwin(ctx, id)
	if err != nil || t == nil {
		return nil, err
	}
	c, err := s.Constraints(ctx, id, t.Type)
	if err != nil {
		return nil, err
	}
	topo, err := s.Topology(ctx, id)
	if err != nil {
		return nil, err
	}
	return &domain.AssetState{
		Asset:       domain.Asset{ID: t.AssetID, Type: t.Type, Location: t.Location},
		Metrics:     t.Metrics,
		LastUpdated: t.LastUpdated,
		Constraints: c,
		Topology:    topo,
	}, nil
}
