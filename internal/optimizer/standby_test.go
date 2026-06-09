package optimizer

import (
	"fmt"
	"testing"

	"dcts/internal/domain"
)

// stateWith builds a server AssetState with the given temperature (optional) and a number
// of active coolant pumps, for exercising the coolingStandby policy.
func stateWith(temp float64, hasTemp bool, activePumps int) *domain.AssetState {
	s := &domain.AssetState{Constraints: domain.Constraints{TempMaxC: 85}}
	s.ID = "srv-1" // promoted from embedded Asset
	s.Metrics = domain.StateMetrics{}
	if hasTemp {
		s.Metrics["temperature"] = domain.Cell{V: temp}
	}
	for i := 0; i < activePumps; i++ {
		s.Topology.Connected = append(s.Topology.Connected, domain.SupplyNode{
			ID:             fmt.Sprintf("wp%d", i+1),
			Type:           "water-pump",
			ConnectionType: "coolant",
			Active:         true,
		})
	}
	return s
}

func TestCoolingStandby_CoolWithRedundancyPutsPumpOnStandby(t *testing.T) {
	p := coolingStandby(stateWith(60, true, 2)) // 60°C < 85-10; two active pumps
	if p == nil {
		t.Fatal("expected a standby proposal when running cool with a redundant pump")
	}
	if p.ActionType != domain.ActionDisconnectResource {
		t.Errorf("action = %q, want %q", p.ActionType, domain.ActionDisconnectResource)
	}
	if p.ConnectionType != "coolant" {
		t.Errorf("connection_type = %q, want coolant", p.ConnectionType)
	}
	if p.ResourceID != "wp2" { // newest-connected redundant pump is the prunable one
		t.Errorf("resource_id = %q, want wp2", p.ResourceID)
	}
}

func TestCoolingStandby_HotDoesNothing(t *testing.T) {
	if p := coolingStandby(stateWith(80, true, 2)); p != nil { // 80°C is within 10 of T_max
		t.Errorf("expected nil when hot, got %+v", p)
	}
}

func TestCoolingStandby_NeverStandbyTheLastPump(t *testing.T) {
	if p := coolingStandby(stateWith(60, true, 1)); p != nil {
		t.Errorf("expected nil with only one active pump, got %+v", p)
	}
}

func TestCoolingStandby_NoTemperatureReading(t *testing.T) {
	if p := coolingStandby(stateWith(0, false, 2)); p != nil {
		t.Errorf("expected nil without a temperature reading, got %+v", p)
	}
}

// withBackup adds n available (inactive) coolant pumps to the state.
func withBackup(s *domain.AssetState, n int) *domain.AssetState {
	for i := 0; i < n; i++ {
		s.Topology.Available = append(s.Topology.Available, domain.SupplyNode{
			ID: fmt.Sprintf("bk%d", i+1), Type: "water-pump", ConnectionType: "coolant",
		})
	}
	return s
}

func TestCoolingBoost_HotWithAvailablePumpConnectsIt(t *testing.T) {
	p := coolingBoost(withBackup(stateWith(90, true, 1), 1)) // 90°C > T_max-4; spare pump available
	if p == nil {
		t.Fatal("expected a connect proposal when hot with an available pump")
	}
	if p.ActionType != domain.ActionConnectResource {
		t.Errorf("action = %q, want %q", p.ActionType, domain.ActionConnectResource)
	}
	if p.ConnectionType != "coolant" {
		t.Errorf("connection_type = %q, want coolant", p.ConnectionType)
	}
	if p.ResourceID != "bk1" {
		t.Errorf("resource_id = %q, want bk1", p.ResourceID)
	}
}

func TestCoolingBoost_HotWithNoSparePumpDefersToLLM(t *testing.T) {
	if p := coolingBoost(stateWith(90, true, 1)); p != nil {
		t.Errorf("expected nil when hot with no available pump (so the LLM decides), got %+v", p)
	}
}

func TestCoolingBoost_CoolDoesNothing(t *testing.T) {
	if p := coolingBoost(withBackup(stateWith(60, true, 1), 1)); p != nil {
		t.Errorf("expected nil when running cool, got %+v", p)
	}
}
