package store

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"dcts/internal/domain"
)

func itoa(n int) string { return strconv.Itoa(n) }

// Command is one row of the actuation log (a proposal + its verdict + status).
type Command struct {
	CommandID       string          `json:"command_id"`
	AssetID         string          `json:"asset_id"`
	AnalysisID      string          `json:"analysis_id"`
	ProposedAction  json.RawMessage `json:"proposed_action"`
	PhysicsVerdict  json.RawMessage `json:"physics_verdict"`
	Status          string          `json:"status"`
	RejectionReason *string         `json:"rejection_reason"`
	OperatorNotes   *string         `json:"operator_notes"`
	LLMTurns        *int            `json:"llm_turns"`
	CycleSeconds    *float64        `json:"cycle_duration_seconds"`
	CreatedAt       time.Time       `json:"created_at"`
	DispatchedAt    *time.Time      `json:"dispatched_at"`
}

// NewCommand is the optimizer's persisted result for one cycle.
type NewCommand struct {
	CommandID       string
	AssetID         string
	AnalysisID      string
	ProposedAction  any
	PhysicsVerdict  any // nil if no verdict (LLM/sim failure)
	Status          string
	RejectionReason string
	LLMTurns        int
	CycleSeconds    float64
	Dispatched      bool
}

func (s *Store) InsertCommand(ctx context.Context, c NewCommand) error {
	action, _ := json.Marshal(c.ProposedAction)
	var verdict []byte
	if c.PhysicsVerdict != nil {
		verdict, _ = json.Marshal(c.PhysicsVerdict)
	}
	var dispatchedAt *time.Time
	if c.Dispatched {
		now := time.Now().UTC()
		dispatchedAt = &now
	}
	var reason *string
	if c.RejectionReason != "" {
		reason = &c.RejectionReason
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO action_commands
			    (command_id, asset_id, analysis_id, proposed_action, physics_verdict,
			     status, rejection_reason, llm_turns, cycle_duration_seconds, dispatched_at)
			VALUES ($1,$2,$3,$4::jsonb,$5,$6,$7,$8,$9,$10)`,
			c.CommandID, c.AssetID, c.AnalysisID, action, nullJSON(verdict),
			c.Status, reason, c.LLMTurns, c.CycleSeconds, dispatchedAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`UPDATE digital_twin_state SET last_analysis_id=$1, updated_at=NOW() WHERE asset_id=$2`,
			c.AnalysisID, c.AssetID)
		return err
	})
}

func nullJSON(b []byte) any {
	if b == nil {
		return nil
	}
	return b
}

func (s *Store) GetCommand(ctx context.Context, id string) (*Command, error) {
	rows, _ := s.pool.Query(ctx, selectCommands+` WHERE command_id=$1`, id)
	cmds, err := scanCommands(rows)
	if err != nil || len(cmds) == 0 {
		return nil, err
	}
	return &cmds[0], nil
}

func (s *Store) ListCommands(ctx context.Context, status, assetID string, limit, offset int) (int, []Command, error) {
	return s.queryCommands(ctx, status, assetID, "", limit, offset)
}

func (s *Store) ListAnalyses(ctx context.Context, assetID, status string, limit, offset int) (int, []Command, error) {
	return s.queryCommands(ctx, status, assetID, "require-asset", limit, offset)
}

func (s *Store) queryCommands(ctx context.Context, status, assetID, _mode string, limit, offset int) (int, []Command, error) {
	where := ` WHERE 1=1`
	args := []any{}
	if assetID != "" {
		args = append(args, assetID)
		where += " AND asset_id=$" + itoa(len(args))
	}
	if status != "" {
		args = append(args, status)
		where += " AND status=$" + itoa(len(args))
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM action_commands`+where, args...).
		Scan(&total); err != nil {
		return 0, nil, err
	}
	args = append(args, limit, offset)
	q := selectCommands + where + " ORDER BY created_at DESC LIMIT $" +
		itoa(len(args)-1) + " OFFSET $" + itoa(len(args))
	rows, _ := s.pool.Query(ctx, q, args...)
	cmds, err := scanCommands(rows)
	return total, cmds, err
}

const selectCommands = `
	SELECT command_id, asset_id, COALESCE(analysis_id,''), proposed_action, physics_verdict,
	       status, rejection_reason, operator_notes, llm_turns,
	       cycle_duration_seconds::float8, created_at, dispatched_at
	FROM action_commands`

func scanCommands(rows pgx.Rows) ([]Command, error) {
	defer rows.Close()
	var out []Command
	for rows.Next() {
		var c Command
		if err := rows.Scan(&c.CommandID, &c.AssetID, &c.AnalysisID, &c.ProposedAction,
			&c.PhysicsVerdict, &c.Status, &c.RejectionReason, &c.OperatorNotes,
			&c.LLMTurns, &c.CycleSeconds, &c.CreatedAt, &c.DispatchedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Approve dispatches a Pending command (operator review path).
func (s *Store) Approve(ctx context.Context, id, notes string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE action_commands SET status='Approved', operator_notes=$2,
		    approved_at=NOW(), dispatched_at=NOW()
		WHERE command_id=$1 AND status='Pending'`, id, nilIfEmpty(notes))
	return tag.RowsAffected() > 0, err
}

// Reject closes out a Pending command.
func (s *Store) Reject(ctx context.Context, id, reason string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE action_commands SET status='Rejected', rejection_reason=$2, rejected_at=NOW()
		WHERE command_id=$1 AND status='Pending'`, id, reason)
	return tag.RowsAffected() > 0, err
}

// HasOpenMaintenance reports whether a Pending schedule_maintenance command already
// exists for the given resource (the supply node id in proposed_action.resource_id), so
// the optimizer doesn't re-flag the same degraded unit every analysis cycle.
func (s *Store) HasOpenMaintenance(ctx context.Context, resourceID string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM action_commands
			WHERE status='Pending'
			  AND proposed_action->>'action_type'='schedule_maintenance'
			  AND proposed_action->>'resource_id'=$1)`, resourceID).Scan(&exists)
	return exists, err
}

func (s *Store) InsertTraining(ctx context.Context, assetID string, p domain.Proposal,
	stateSnapshot domain.StateMetrics, verdict domain.Verdict, model string, turns int) error {
	snap, _ := json.Marshal(stateSnapshot)
	action, _ := json.Marshal(p)
	vj, _ := json.Marshal(verdict)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO training_data
		    (proposal_id, asset_id, state_snapshot, proposed_action, physics_verdict,
		     rejection_reason, llm_model, llm_turns_taken)
		VALUES ($1,$2,$3::jsonb,$4::jsonb,$5::jsonb,$6,$7,$8)`,
		p.ID, assetID, snap, action, vj, verdict.Reason, model, turns)
	return err
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
