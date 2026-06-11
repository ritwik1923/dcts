// Package physics is the deterministic gate. The LLM proposes; physics validates;
// only proposals that pass dispatch (DESIGN.md). It implements domain.Simulator.
package physics

import (
	"context"
	"fmt"
	"math"
	"time"

	"dcts/internal/domain"
)

// Simulator runs a simple, bounded, repeatable forward model and checks the predicted
// state against the asset's safe limits.
type Simulator struct{ Latency time.Duration }

func New(latency time.Duration) *Simulator { return &Simulator{Latency: latency} }

func (s *Simulator) Simulate(ctx context.Context, p domain.Proposal, st domain.AssetState, minutes int) domain.Verdict {
	if s.Latency > 0 { // emulate the ~20s gate when asked
		select {
		case <-time.After(s.Latency):
		case <-ctx.Done():
			return domain.Verdict{Passed: false, Reason: "physics sim cancelled"}
		}
	}
	if minutes <= 0 {
		minutes = 5
	}
	c := st.Constraints
	temp := st.Metrics.Val("temperature", 70)
	humidity := st.Metrics.Val("humidity", 50)
	airflow := st.Metrics.Val("airflow", 8000)
	power := st.Metrics.Val("power", 4)
	m := float64(minutes)

	// Advisory actions (maintenance, operator alerts) have no physical effect and
	// always pass the gate — they exist to put a human in the loop.
	if domain.Advisory(p.ActionType) {
		return domain.Verdict{Passed: true, Confidence: 0.99,
			Predicted: predicted(temp, humidity, airflow, power),
			Reason:    "Advisory action has no immediate physical effect."}
	}

	// Topology actions mutate the resource graph rather than a continuous setpoint;
	// the gate validates feasibility (the resource exists / load stays covered).
	if domain.Topological(p.ActionType) {
		return simulateTopology(p, st, temp, humidity, airflow, power)
	}

	switch p.ActionType {
	// case domain.ActionSetAirflow:
	// 	dAir := p.TargetValue - airflow
	// 	airflow = p.TargetValue
	// 	// More airflow cools, but draws ~0.3 kW per +1000 m3/h.
	// 	temp -= c.CoolingRate * m * (dAir / 1000.0)
	// 	power += 0.3 * (dAir / 1000.0)
	case domain.ActionSetPowerLimit:
		power = math.Min(power, p.TargetValue)
		temp += 0.1 * m // throttling reduces cooling capacity
	default:
		return domain.Verdict{Passed: false, Confidence: 0,
			Reason: fmt.Sprintf("Unknown action_type %q.", p.ActionType)}
	}

	pred := predicted(temp, humidity, airflow, power)
	var violations []string
	if temp > c.TempMaxC {
		violations = append(violations, "temp_max_c")
	}
	if temp < c.TempMinC {
		violations = append(violations, "temp_min_c")
	}
	if power > c.PowerMaxKW {
		violations = append(violations, "power_max_kw")
	}
	if airflow > c.AirflowMaxM3H {
		violations = append(violations, "airflow_max_m3_h")
	}
	if len(violations) > 0 {
		return domain.Verdict{Passed: false, Confidence: 0.88, Predicted: pred,
			Reason:     fmt.Sprintf("Predicted state would violate: %v.", violations),
			Violations: violations}
	}
	// Confidence scales with remaining margin to T_max.
	conf := math.Max(0.5, math.Min(0.99, 0.6+(c.TempMaxC-temp)/20.0))
	return domain.Verdict{Passed: true, Confidence: round2(conf), Predicted: pred,
		Reason: "Safe within all constraints."}
}

// simulateTopology validates a connect_resource / disconnect_resource proposal against
// the asset's resource graph: connecting must reference a real available backup;
// disconnecting must not strand the asset (no last-supply removal, load stays covered).
func simulateTopology(p domain.Proposal, st domain.AssetState, temp, humidity, airflow, power float64) domain.Verdict {
	topo := st.Topology
	connType := p.ConnectionType
	if p.ActionType == domain.ActionConnectResource {
		node, ok := topo.Backup(connType)
		if !ok || (p.ResourceID != "" && p.ResourceID != node.ID) {
			// Accept any registered available backup matching the resource id.
			if !availableHas(topo, p.ResourceID, connType) {
				return domain.Verdict{Passed: false, Confidence: 0.9,
					Reason: fmt.Sprintf("No available %s backup %q to connect.", connType, p.ResourceID)}
			}
		}
		// Added supply relieves the target: extra cooling trims temperature, an extra
		// PDU spreads the electrical load. Bounded, illustrative deltas.
		if connType == "coolant" {
			temp -= 4
		} else {
			power *= 0.9
		}
		return domain.Verdict{Passed: true, Confidence: 0.95,
			Predicted: predicted(temp, humidity, airflow, power),
			Reason:    fmt.Sprintf("Activating backup %s (%s) adds redundancy and relieves load.", p.ResourceID, connType)}
	}

	// disconnect_resource: a DEGRADED node always comes out of service — it isn't reliably
	// serving anyway, so removing it never makes things worse (it may even be safer).
	if node, ok := topo.ConnectedByID(p.ResourceID); ok && node.Degraded() {
		return domain.Verdict{Passed: true, Confidence: 0.9,
			Predicted: predicted(temp, humidity, airflow, power),
			Reason:    fmt.Sprintf("Removing degraded %s %s from service.", connType, p.ResourceID)}
	}
	// Otherwise never remove the last active (healthy) supply of its type.
	if topo.ActiveCount(connType) <= 1 {
		return domain.Verdict{Passed: false, Confidence: 0.95,
			Reason: fmt.Sprintf("Cannot disconnect the only active %s supply.", connType)}
	}
	remaining := topo.ActiveCount(connType) - 1
	if connType == "power" {
		capKW := float64(remaining) * (st.Constraints.PowerCapacityW / 1000.0)
		if power > capKW {
			return domain.Verdict{Passed: false, Confidence: 0.88, Predicted: predicted(temp, humidity, airflow, power),
				Reason: fmt.Sprintf("Disconnecting would exceed remaining power capacity: %.2fkW load > %.2fkW.", power, capKW)}
		}
	}
	return domain.Verdict{Passed: true, Confidence: 0.92,
		Predicted: predicted(temp, humidity, airflow, power),
		Reason:    fmt.Sprintf("Safe to disconnect %s (%s); %d active supply node(s) remain.", p.ResourceID, connType, remaining)}
}

func availableHas(t domain.Topology, id, connType string) bool {
	for _, n := range t.Available {
		if n.ConnectionType == connType && (id == "" || n.ID == id) {
			return true
		}
	}
	return false
}

func predicted(t, h, a, p float64) map[string]float64 {
	return map[string]float64{
		"temperature_c": round2(t), "humidity_pct": round2(h),
		"airflow_m3_h": round2(a), "power_kw": round2(p),
	}
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
