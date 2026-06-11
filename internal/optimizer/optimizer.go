// Package optimizer runs the per-asset ReAct cycle: Observe -> Reason -> Act -> Observe.
// The LLM proposes, the physics gate validates, passing proposals dispatch, failing
// ones park as Pending for the operator and record a training datum. It implements
// scheduler.Analyzer. See docs/phase1/ai-react.md, control-flow.md §4.
package optimizer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"dcts/internal/domain"
	"dcts/internal/store"
)

// Thermal policy thresholds, expressed as headroom below T_max:
//   - within coolBoostHeadroomC of T_max  -> at/near the limit: add cooling
//   - more than coolStandbyHeadroomC below -> plenty of headroom: shed a redundant pump
//
// The gap between them is a deadband that prevents connect/disconnect flapping.
const (
	coolBoostHeadroomC   = 4.0
	coolStandbyHeadroomC = 10.0
)

// coolingBoost is a deterministic, provider-independent policy: when the server is at or
// near its thermal limit and an AVAILABLE coolant pump exists, bring it online for extra
// cooling. This is preferred over raising airflow (which is often already capped, making
// such proposals infeasible). Returns nil when it doesn't apply (no temp reading, not hot,
// or no spare pump), in which case the caller falls through to the LLM.
func coolingBoost(s *domain.AssetState) *domain.Proposal {
	c, ok := s.Metrics["temperature"]
	if !ok || s.Constraints.TempMaxC <= 0 {
		return nil
	}
	if c.V <= s.Constraints.TempMaxC-coolBoostHeadroomC {
		return nil // comfortably below the limit — nothing to relieve
	}
	bk, ok := s.Topology.Backup("coolant")
	if !ok {
		return nil // no available pump to bring online
	}
	return &domain.Proposal{
		ID: "prop-" + tok(), AssetID: s.ID,
		ActionType: domain.ActionConnectResource,
		ResourceID: bk.ID, ConnectionType: "coolant",
		Rationale: fmt.Sprintf("Server temperature %.1f°C is at/near T_max %.0f°C; "+
			"bringing available pump %s online for extra cooling.", c.V, s.Constraints.TempMaxC, bk.ID),
	}
}

// coolingStandby is a deterministic, provider-independent policy: when the server is
// running comfortably below its thermal limit and more than one coolant pump is active,
// put the redundant pump on standby (energy saving). Returns nil when it doesn't apply,
// in which case the caller falls through to the LLM. The physics gate still validates the
// result, so it can never strand the asset (it refuses to remove the last active pump).
func coolingStandby(s *domain.AssetState) *domain.Proposal {
	c, ok := s.Metrics["temperature"]
	if !ok || s.Constraints.TempMaxC <= 0 {
		return nil // no temperature reading or limit — don't act blindly
	}
	if c.V >= s.Constraints.TempMaxC-coolStandbyHeadroomC {
		return nil // not running cool enough
	}
	r, ok := s.Topology.Redundant("coolant")
	if !ok {
		return nil // need >1 active pump; never standby the last one
	}
	return &domain.Proposal{
		ID: "prop-" + tok(), AssetID: s.ID,
		ActionType: domain.ActionDisconnectResource,
		ResourceID: r.ID, ConnectionType: "coolant",
		Rationale: fmt.Sprintf("Server temperature %.1f°C is well below T_max %.0f°C; "+
			"placing redundant pump %s on standby to save energy.", c.V, s.Constraints.TempMaxC, r.ID),
	}
}

func tok() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Repo is the narrow persistence dependency (ISP).
type Repo interface {
	LoadAssetState(ctx context.Context, id string) (*domain.AssetState, error)
	InsertCommand(ctx context.Context, c store.NewCommand) error
	InsertTraining(ctx context.Context, assetID string, p domain.Proposal,
		snapshot domain.StateMetrics, v domain.Verdict, model string, turns int) error
	ClearDirty(ctx context.Context, id string) error
	// ConnectResource / DisconnectResource actuate a topology proposal on the graph.
	// Connect activates an existing edge or creates one if the supply asset exists.
	ConnectResource(ctx context.Context, targetID, supplyID, connType string) error
	DisconnectResource(ctx context.Context, targetID, supplyID string) error
	// IsSupplyNode reports whether the asset is a supply node in some graph; such
	// nodes are evaluated as part of their target's analysis, not independently.
	IsSupplyNode(ctx context.Context, id string) (bool, error)
	// HasOpenMaintenance reports whether a Pending maintenance command already exists for
	// a resource, so the same degraded unit isn't re-flagged every cycle.
	HasOpenMaintenance(ctx context.Context, resourceID string) (bool, error)
}

type Optimizer struct {
	repo       Repo
	llm        domain.LLMClient
	sim        domain.Simulator
	maxTurns   int
	llmTimeout time.Duration
	simTimeout time.Duration
	model      string
	log        *slog.Logger
}

func New(repo Repo, llm domain.LLMClient, sim domain.Simulator, maxTurns int,
	llmTimeout, simTimeout time.Duration, model string, log *slog.Logger) *Optimizer {
	return &Optimizer{repo: repo, llm: llm, sim: sim, maxTurns: maxTurns,
		llmTimeout: llmTimeout, simTimeout: simTimeout, model: model, log: log}
}

// Analyze runs one cycle for an asset and persists the resulting action_command.
func (o *Optimizer) Analyze(ctx context.Context, assetID string) {
	start := time.Now()
	state, err := o.repo.LoadAssetState(ctx, assetID)
	if err != nil {
		o.log.Error("load state failed", "asset", assetID, "err", err)
		return
	}
	if state == nil {
		o.log.Warn("asset vanished mid-cycle", "asset", assetID)
		return
	}
	// Supply nodes (pumps, PDUs) are reasoned about by their target asset's cycle, so
	// they don't run their own analysis — that would produce noisy/conflicting commands.
	if supply, err := o.repo.IsSupplyNode(ctx, assetID); err == nil && supply {
		_ = o.repo.ClearDirty(ctx, assetID)
		return
	}
	ids := newIDs()

	// --- Reason -------------------------------------------------------
	// Deterministic thermal policy takes precedence (provider-independent, so it holds
	// under Mistral or the Fake): bring a spare pump online when hot, or shed a
	// redundant one when cool. Otherwise, the bounded LLM step runs.
	var res domain.ReasoningResult
	if p := coolingBoost(state); p != nil {
		res = domain.ReasoningResult{Proposal: p, Turns: 0}
	} else if p := coolingStandby(state); p != nil {
		res = domain.ReasoningResult{Proposal: p, Turns: 0}
	} else {
		rctx, cancel := context.WithTimeout(ctx, o.llmTimeout)
		r, err := o.llm.Reason(rctx, *state, o.maxTurns)
		cancel()
		if err != nil {
			reason := "LLM error: " + err.Error()
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "LLM reasoning timeout"
			}
			o.park(ctx, ids, state, nil, nil, reason, 0, start, false)
			return
		}
		res = r
	}
	if res.Proposal == nil {
		o.park(ctx, ids, state, nil, nil, "No proposal produced", res.Turns, start, false)
		return
	}
	proposal := res.Proposal

	// --- Act (the physics gate) ---------------------------------------
	sctx, cancel2 := context.WithTimeout(ctx, o.simTimeout)
	verdict := o.sim.Simulate(sctx, *proposal, *state, 5)
	cancel2()

	// --- Observe the verdict -> final action --------------------------
	if verdict.Passed {
		// schedule_maintenance is human-in-the-loop: it passes the gate but is parked
		// as Pending for an operator to approve, not auto-dispatched (req §4-C).
		if proposal.ActionType == domain.ActionMaintenance {
			// Don't re-flag a unit that already has an open maintenance ticket.
			if proposal.ResourceID != "" {
				if open, _ := o.repo.HasOpenMaintenance(ctx, proposal.ResourceID); open {
					_ = o.repo.ClearDirty(ctx, state.ID)
					return
				}
			}
			o.park(ctx, ids, state, proposal, &verdict, "Maintenance proposed; awaiting operator approval",
				res.Turns, start, false)
			return
		}
		o.approve(ctx, ids, state, proposal, verdict, res.Turns, start)
		return
	}
	o.park(ctx, ids, state, proposal, &verdict, verdict.Reason, res.Turns, start, true)
}

type ids struct{ command, analysis string }

func newIDs() ids { return ids{command: "cmd-" + tok(), analysis: "an-" + tok()} }

func (o *Optimizer) approve(ctx context.Context, id ids, s *domain.AssetState,
	p *domain.Proposal, v domain.Verdict, turns int, start time.Time) {
	dur := secs(start)
	if err := o.repo.InsertCommand(ctx, store.NewCommand{
		CommandID: id.command, AssetID: s.ID, AnalysisID: id.analysis,
		ProposedAction: p, PhysicsVerdict: v, Status: "Approved",
		LLMTurns: turns, CycleSeconds: dur, Dispatched: true,
	}); err != nil {
		o.log.Error("insert approved command failed", "asset", s.ID, "err", err)
		return
	}
	// Topology actions actuate by mutating the resource graph so the twin/UI reflect
	// the new edge state (Phase 1's real "dispatch" for connect/disconnect).
	if domain.Topological(p.ActionType) {
		var aerr error
		if p.ActionType == domain.ActionConnectResource {
			aerr = o.repo.ConnectResource(ctx, s.ID, p.ResourceID, p.ConnectionType)
		} else {
			aerr = o.repo.DisconnectResource(ctx, s.ID, p.ResourceID)
		}
		if aerr != nil {
			o.log.Error("edge actuation failed", "asset", s.ID, "resource", p.ResourceID, "err", aerr)
		}
	}
	// Phase 1 dispatch = log it (Phase 2 sends actuation to a control bus / alerts to ops).
	switch {
	case p.ActionType == domain.ActionSendAlert:
		o.log.Info("ALERT", "command", id.command, "asset", s.ID,
			"severity", p.Severity, "rationale", p.Rationale, "secs", dur)
	case domain.Topological(p.ActionType):
		o.log.Info("DISPATCH", "command", id.command, "asset", s.ID,
			"action", p.ActionType, "resource", p.ResourceID, "edge", p.ConnectionType,
			"confidence", v.Confidence, "secs", dur)
	default:
		o.log.Info("DISPATCH", "command", id.command, "asset", s.ID,
			"action", p.ActionType, "target", p.TargetValue, "confidence", v.Confidence, "secs", dur)
	}
	_ = o.repo.ClearDirty(ctx, s.ID)
}

func (o *Optimizer) park(ctx context.Context, id ids, s *domain.AssetState,
	p *domain.Proposal, v *domain.Verdict, reason string, turns int, start time.Time, training bool) {
	dur := secs(start)
	action := any(p)
	if p == nil {
		action = map[string]any{"action_type": nil, "target_value": nil, "rationale": nil}
	}
	var verdict any
	if v != nil {
		verdict = *v
	}
	if err := o.repo.InsertCommand(ctx, store.NewCommand{
		CommandID: id.command, AssetID: s.ID, AnalysisID: id.analysis,
		ProposedAction: action, PhysicsVerdict: verdict, Status: "Pending",
		RejectionReason: reason, LLMTurns: turns, CycleSeconds: dur, Dispatched: false,
	}); err != nil {
		o.log.Error("insert pending command failed", "asset", s.ID, "err", err)
		return
	}
	if training && p != nil && v != nil {
		if err := o.repo.InsertTraining(ctx, s.ID, *p, s.Metrics, *v, o.model, turns); err != nil {
			o.log.Error("insert training datum failed", "asset", s.ID, "err", err)
		}
	}
	o.log.Info("PENDING", "command", id.command, "asset", s.ID, "reason", reason, "secs", dur)
	_ = o.repo.ClearDirty(ctx, s.ID)
}

func secs(start time.Time) float64 {
	return float64(time.Since(start).Milliseconds()) / 1000.0
}
