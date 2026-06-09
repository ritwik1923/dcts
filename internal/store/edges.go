package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"dcts/internal/domain"
)

// Edge is one persisted resource-graph connection row.
type Edge struct {
	TargetID       string `json:"target_asset_id"`
	SupplyID       string `json:"supply_asset_id"`
	ConnectionType string `json:"connection_type"`
	Active         bool   `json:"active"`
}

// UpsertEdge registers (or re-points) one edge. Used by baseline topology setup; the
// active flag is toggled at runtime by ActivateEdge/DeactivateEdge.
func (s *Store) UpsertEdge(ctx context.Context, e Edge) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO resource_edges (target_asset_id, supply_asset_id, connection_type, active, activated_at)
		VALUES ($1,$2,$3,$4, CASE WHEN $4 THEN NOW() END)
		ON CONFLICT (target_asset_id, supply_asset_id, connection_type) DO UPDATE SET
		    active = EXCLUDED.active,
		    activated_at = CASE WHEN EXCLUDED.active THEN NOW() ELSE resource_edges.activated_at END`,
		e.TargetID, e.SupplyID, e.ConnectionType, e.Active)
	return err
}

// DeleteEdge unplugs one supply node from a target (removes the edge; keeps both assets).
// Reports whether a row was actually removed.
func (s *Store) DeleteEdge(ctx context.Context, targetID, supplyID string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM resource_edges WHERE target_asset_id=$1 AND supply_asset_id=$2`, targetID, supplyID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ConnectResource actuates a connect_resource action: activate an existing edge if one
// is registered, otherwise create one (active) when the supply is a real asset. Deriving
// the connection type from the asset type when not supplied. This single path is used by
// both the optimizer's auto-dispatch and an operator's manual approval, so a connect
// always moves the edge — even for a backup that was never pre-wired.
func (s *Store) ConnectResource(ctx context.Context, targetID, supplyID, connType string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE resource_edges SET active=true, activated_at=NOW()
		WHERE target_asset_id=$1 AND supply_asset_id=$2`, targetID, supplyID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil // existing edge activated
	}
	var assetType string
	err = s.pool.QueryRow(ctx, `SELECT type FROM assets WHERE asset_id=$1`, supplyID).Scan(&assetType)
	if err == pgx.ErrNoRows {
		return fmt.Errorf("resource %q is not a registered asset — nothing to connect", supplyID)
	}
	if err != nil {
		return err
	}
	if connType == "" {
		connType = "coolant"
		if assetType == "pdu" {
			connType = "power"
		}
	}
	return s.UpsertEdge(ctx, Edge{TargetID: targetID, SupplyID: supplyID, ConnectionType: connType, Active: true})
}

// DisconnectResource actuates a disconnect_resource action (puts the edge on standby).
func (s *Store) DisconnectResource(ctx context.Context, targetID, supplyID string) error {
	return s.SetEdgeActive(ctx, targetID, supplyID, false)
}

// SetEdgeActive flips a single edge on/off (the connect/disconnect actuation).
func (s *Store) SetEdgeActive(ctx context.Context, targetID, supplyID string, active bool) error {
	col := "deactivated_at"
	if active {
		col = "activated_at"
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE resource_edges SET active=$3, `+col+`=NOW()
		WHERE target_asset_id=$1 AND supply_asset_id=$2`, targetID, supplyID, active)
	return err
}

// ListEdges returns all edges for a target asset.
func (s *Store) ListEdges(ctx context.Context, targetID string) ([]Edge, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT target_asset_id, supply_asset_id, connection_type, active
		FROM resource_edges WHERE target_asset_id=$1 ORDER BY connection_type, supply_asset_id`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Edge
	for rows.Next() {
		var e Edge
		if err := rows.Scan(&e.TargetID, &e.SupplyID, &e.ConnectionType, &e.Active); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AllEdges returns every resource edge in the system (data-centre-wide graph).
func (s *Store) AllEdges(ctx context.Context) ([]Edge, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT target_asset_id, supply_asset_id, connection_type, active
		FROM resource_edges ORDER BY target_asset_id, connection_type, supply_asset_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Edge
	for rows.Next() {
		var e Edge
		if err := rows.Scan(&e.TargetID, &e.SupplyID, &e.ConnectionType, &e.Active); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// IsSupplyNode reports whether the asset is referenced as a supply in any edge.
func (s *Store) IsSupplyNode(ctx context.Context, id string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM resource_edges WHERE supply_asset_id=$1)`, id).Scan(&exists)
	return exists, err
}

// Topology assembles a target asset's resource graph: each edge joined with the supply
// node's type and latest folded metrics, split into connected (active) and available
// (registered backups). Returns an empty graph for assets with no edges.
func (s *Store) Topology(ctx context.Context, targetID string) (domain.Topology, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.supply_asset_id, a.type, e.connection_type, e.active, COALESCE(t.metrics,'{}'::jsonb)
		FROM resource_edges e
		JOIN assets a ON a.asset_id = e.supply_asset_id
		LEFT JOIN digital_twin_state t ON t.asset_id = e.supply_asset_id
		WHERE e.target_asset_id=$1
		ORDER BY e.connection_type, e.supply_asset_id`, targetID)
	if err != nil {
		return domain.Topology{}, err
	}
	defer rows.Close()
	var topo domain.Topology
	for rows.Next() {
		var n domain.SupplyNode
		var raw []byte
		if err := rows.Scan(&n.ID, &n.Type, &n.ConnectionType, &n.Active, &raw); err != nil {
			return domain.Topology{}, err
		}
		n.Metrics = domain.StateMetrics{}
		_ = json.Unmarshal(raw, &n.Metrics)
		if n.Active {
			topo.Connected = append(topo.Connected, n)
		} else {
			topo.Available = append(topo.Available, n)
		}
	}
	return topo, rows.Err()
}
