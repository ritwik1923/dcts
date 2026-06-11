// Package llm is the reasoning seam (ai-react.md §9). Phase 1 ships a deterministic,
// offline Fake so the whole pipeline runs with no API key; a Mistral stub sits behind
// the same domain.LLMClient interface. Swapping providers is a config change.
package llm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"dcts/internal/config"
	"dcts/internal/domain"
)

// New selects the provider from config (DIP: callers depend on domain.LLMClient).
func New(cfg config.Config) (domain.LLMClient, error) {
	switch cfg.LLMProvider {
	case "mistral":
		if cfg.MistralAPIKey == "" {
			return nil, errors.New("LLM_PROVIDER=mistral but MISTRAL_API_KEY is unset")
		}
		return NewMistral(cfg.MistralAPIKey, cfg.LLMModel), nil
	case "fake", "":
		return &Fake{Latency: cfg.LLMLatency}, nil
	default:
		return nil, fmt.Errorf("unknown LLM_PROVIDER %q", cfg.LLMProvider)
	}
}

// Fake is rule-based "reasoning" — it nudges airflow toward the temperature setpoint
// in bounded steps and caps power if it drifts high. One proposal per cycle, so
// turns is always within max_turns.
type Fake struct{ Latency time.Duration }

func (f *Fake) Reason(ctx context.Context, s domain.AssetState, maxTurns int) (domain.ReasoningResult, error) {
	if f.Latency > 0 { // emulate the ~30s reasoning step when asked
		select {
		case <-time.After(f.Latency):
		case <-ctx.Done():
			return domain.ReasoningResult{}, ctx.Err()
		}
	}
	c := s.Constraints
	temp := s.Metrics.Val("temperature", 70)
	power := s.Metrics.Val("power", 4)
	vibration := s.Metrics.Val("vibration", 0)

	p := &domain.Proposal{ID: "prop-" + token(), AssetID: s.ID}

	// --- Graph-aware reasoning (runs before single-asset rules) ---------------
	// The target asset evaluates its resource graph: fail over degraded supplies,
	// add backups under load, and prune redundant ones when idle. One action per
	// cycle, so multi-step flows (connect WP2 → disconnect WP1 → maintenance)
	// sequence across successive analysis windows.
	if gp := f.graphAction(s, temp, power, p); gp != nil {
		return domain.ReasoningResult{Proposal: gp, Turns: 1}, nil
	}

	switch {
	case vibration > c.VibrationMaxHz && c.VibrationMaxHz > 0:
		// Bearing/fan health threshold breached — escalate to operators.
		p.ActionType = domain.ActionSendAlert
		p.Severity = "warning"
		p.Rationale = fmt.Sprintf("Vibration %.1fHz exceeds bearing threshold %.1fHz; "+
			"possible fan/bearing wear. Operator inspection advised.", vibration, c.VibrationMaxHz)
	case temp > c.TempMaxC:
		// Already breaching the thermal limit cooling alone can't clear — alert.
		p.ActionType = domain.ActionSendAlert
		p.Severity = "critical"
		p.Rationale = fmt.Sprintf("Temperature %.1fC has breached T_max %.0fC; "+
			"emergency cooling alone is insufficient. Escalating to operators.", temp, c.TempMaxC)
	case power > 0.9*c.PowerMaxKW:
		p.ActionType = domain.ActionSetPowerLimit
		p.TargetValue = round0(0.85 * c.PowerMaxKW)
		p.Rationale = fmt.Sprintf("Power %.1fkW approaching cap %.1fkW; throttle the PDU.",
			power, c.PowerMaxKW)
	// case temp > c.TempMaxC-4:
	// 	p.ActionType = domain.ActionSetAirflow
	// 	p.TargetValue = round0(min(airflow*1.06, c.AirflowMaxM3H))
	// 	p.Rationale = fmt.Sprintf("Temperature %.1fC nearing T_max %.0fC; raise airflow to %.0f m3/h.",
	// 		temp, c.TempMaxC, p.TargetValue)
	// default:
	// 	p.ActionType = domain.ActionSetAirflow
	// 	p.TargetValue = round0(max(airflow*0.98, 6000))
	// 	p.Rationale = fmt.Sprintf("Temperature %.1fC has headroom; trim airflow to %.0f m3/h for efficiency.",
	// 		temp, p.TargetValue)
	}
	return domain.ReasoningResult{Proposal: p, Turns: 1}, nil
}

// graphAction encodes the deterministic resource-graph policy. It returns nil when no
// topology action applies (the caller then falls through to single-asset rules).
func (f *Fake) graphAction(s domain.AssetState, temp, power float64, p *domain.Proposal) *domain.Proposal {
	c := s.Constraints
	topo := s.Topology
	if len(topo.Connected) == 0 && len(topo.Available) == 0 {
		return nil // not a graph target
	}

	// A degraded supply (coolant pump or power PDU) must come OUT OF SERVICE — it can't be
	// trusted to serve. Policy: bring a backup online first if one exists (so the target
	// isn't stranded), then disconnect the degraded unit unconditionally — even if it's the
	// last of its kind (the physics gate permits removing a degraded node).
	for _, ct := range []string{"coolant", "power"} {
		deg, ok := degradedNode(topo.Connected, ct)
		if !ok {
			continue
		}
		// 1. Fail over to an available backup first, so the target keeps service.
		if bk, has := topo.Backup(ct); has {
			p.ActionType = domain.ActionConnectResource
			p.ResourceID, p.ConnectionType = bk.ID, ct
			p.Rationale = fmt.Sprintf("Failover: %s — activating backup %s %s before taking it offline.",
				degradeReason(deg), supplyKind(ct), bk.ID)
			return p
		}
		// 2. No backup left to bring online → take the degraded unit out of service now.
		p.ActionType = domain.ActionDisconnectResource
		p.ResourceID, p.ConnectionType = deg.ID, ct
		p.Rationale = fmt.Sprintf("Taking degraded %s %s out of service (%s).",
			supplyKind(ct), deg.ID, degradeReason(deg))
		return p
	}
	// 3. A degraded unit now on standby (failed over / taken offline) → flag it for
	//    maintenance, parked Pending for an operator to acknowledge.
	for _, ct := range []string{"coolant", "power"} {
		if deg, ok := degradedNode(topo.Available, ct); ok {
			p.ActionType = domain.ActionMaintenance
			p.ResourceID = deg.ID
			p.TargetValue = 24 // schedule within 24h
			p.Rationale = fmt.Sprintf("%s %s is out of service after degradation (%s); schedule maintenance within 24h.",
				supplyKind(ct), deg.ID, degradeReason(deg))
			return p
		}
	}

	// 4. Resource addition under load: prefer activating a backup over throttling.
	if power > 0.9*c.PowerMaxKW {
		if bk, has := topo.Backup("power"); has {
			p.ActionType = domain.ActionConnectResource
			p.ResourceID, p.ConnectionType = bk.ID, "power"
			p.Rationale = fmt.Sprintf("Power %.1fkW nearing cap %.1fkW; activating PDU %s to share the load.",
				power, c.PowerMaxKW, bk.ID)
			return p
		}
	}
	if temp > c.TempMaxC-4 {
		if bk, has := topo.Backup("coolant"); has {
			p.ActionType = domain.ActionConnectResource
			p.ResourceID, p.ConnectionType = bk.ID, "coolant"
			p.Rationale = fmt.Sprintf("Temperature %.1fC nearing T_max %.0fC; activating pump %s for extra cooling.",
				temp, c.TempMaxC, bk.ID)
			return p
		}
	}

	// 5. Prune redundant backups when the load has subsided (saves energy / PUE).
	if power < 0.5*c.PowerMaxKW && temp < c.TempMaxC-10 {
		if r, ok := topo.Redundant("power"); ok {
			p.ActionType = domain.ActionDisconnectResource
			p.ResourceID, p.ConnectionType = r.ID, "power"
			p.Rationale = fmt.Sprintf("Load subsided (%.1fkW, %.1fC); pruning redundant PDU %s to improve PUE.",
				power, temp, r.ID)
			return p
		}
		if r, ok := topo.Redundant("coolant"); ok {
			p.ActionType = domain.ActionDisconnectResource
			p.ResourceID, p.ConnectionType = r.ID, "coolant"
			p.Rationale = fmt.Sprintf("Load subsided (%.1fkW, %.1fC); pruning redundant pump %s to improve PUE.",
				power, temp, r.ID)
			return p
		}
	}
	return nil
}

// degradedNode finds a supply node of the given connection type whose output has dropped
// well below its intake — a pump's outlet collapsing (blockage / failing impeller) or a
// PDU's outtake collapsing relative to grid intake (a delivery fault).
func degradedNode(nodes []domain.SupplyNode, connType string) (domain.SupplyNode, bool) {
	for _, n := range nodes {
		if n.ConnectionType == connType && n.Degraded() {
			return n, true
		}
	}
	return domain.SupplyNode{}, false
}

// supplyKind is the human label for a connection type.
func supplyKind(connType string) string {
	if connType == "power" {
		return "PDU"
	}
	return "pump"
}

// degradeReason describes, in operator-readable terms, what went wrong with a supply node.
func degradeReason(n domain.SupplyNode) string {
	if n.ConnectionType == "power" {
		return fmt.Sprintf("PDU %s shows an abnormal power ratio (intake %.0f W → outtake %.0f W), indicating a delivery fault",
			n.ID, n.Metrics.Val("power_intake", 0), n.Metrics.Val("power_outtake", 0))
	}
	return fmt.Sprintf("pump %s outlet has collapsed (intake %.0f → outlet %.0f L/min), indicating a blockage or failing impeller",
		n.ID, n.Metrics.Val("water_intake", 0), n.Metrics.Val("water_outlet", 0))
}

func token() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func round0(f float64) float64 {
	if f < 0 {
		return -round0(-f)
	}
	return float64(int64(f + 0.5))
}
