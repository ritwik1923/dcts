package physics

import (
	"context"
	"testing"
	"time"

	"dcts/internal/domain"
)

func baseState(topo domain.Topology, powerKW float64) domain.AssetState {
	return domain.AssetState{
		Asset:   domain.Asset{ID: "server1", Type: "server"},
		Metrics: domain.StateMetrics{"power": {V: powerKW, TS: time.Now()}, "temperature": {V: 70, TS: time.Now()}},
		Constraints: domain.Constraints{
			TempMaxC: 85, PowerMaxKW: 5, AirflowMaxM3H: 9000, CoolingRate: 0.5,
			PowerCapacityW: 5000, WaterCapacityLMin: 60,
		},
		Topology: topo,
	}
}

func TestConnectResource(t *testing.T) {
	topo := domain.Topology{
		Connected: []domain.SupplyNode{{ID: "wp1", ConnectionType: "coolant", Active: true}},
		Available: []domain.SupplyNode{{ID: "wp2", ConnectionType: "coolant"}},
	}
	sim := New(0)

	v := sim.Simulate(context.Background(),
		domain.Proposal{ActionType: domain.ActionConnectResource, ResourceID: "wp2", ConnectionType: "coolant"},
		baseState(topo, 4), 5)
	if !v.Passed {
		t.Fatalf("connect to available backup should pass; got %q", v.Reason)
	}

	// No matching available backup of that type -> reject.
	v = sim.Simulate(context.Background(),
		domain.Proposal{ActionType: domain.ActionConnectResource, ResourceID: "pdu2", ConnectionType: "power"},
		baseState(topo, 4), 5)
	if v.Passed {
		t.Fatalf("connect with no available power backup should fail")
	}
}

func TestDisconnectResource(t *testing.T) {
	sim := New(0)
	twoPDUs := domain.Topology{Connected: []domain.SupplyNode{
		{ID: "pdu1", ConnectionType: "power", Active: true},
		{ID: "pdu2", ConnectionType: "power", Active: true},
	}}

	// Disconnect one of two PDUs while load fits the remaining one (5kW cap) -> pass.
	v := sim.Simulate(context.Background(),
		domain.Proposal{ActionType: domain.ActionDisconnectResource, ResourceID: "pdu2", ConnectionType: "power"},
		baseState(twoPDUs, 4), 5)
	if !v.Passed {
		t.Fatalf("disconnect with covered load should pass; got %q", v.Reason)
	}

	// Same topology but load exceeds the single remaining PDU's capacity -> reject.
	v = sim.Simulate(context.Background(),
		domain.Proposal{ActionType: domain.ActionDisconnectResource, ResourceID: "pdu2", ConnectionType: "power"},
		baseState(twoPDUs, 6), 5)
	if v.Passed {
		t.Fatalf("disconnect that strands load should fail")
	}

	// Disconnecting the only active (healthy) supply of its type -> reject.
	onePDU := domain.Topology{Connected: []domain.SupplyNode{{ID: "pdu1", ConnectionType: "power", Active: true}}}
	v = sim.Simulate(context.Background(),
		domain.Proposal{ActionType: domain.ActionDisconnectResource, ResourceID: "pdu1", ConnectionType: "power"},
		baseState(onePDU, 2), 5)
	if v.Passed {
		t.Fatalf("disconnecting the last healthy power supply should fail")
	}

	// A DEGRADED node always comes out of service, even as the last active supply.
	degradedPump := domain.Topology{Connected: []domain.SupplyNode{{
		ID: "wp1", ConnectionType: "coolant", Active: true,
		Metrics: domain.StateMetrics{
			"water_intake": {V: 52, TS: time.Now()},
			"water_outlet": {V: 18, TS: time.Now()}, // collapsed -> degraded
		},
	}}}
	v = sim.Simulate(context.Background(),
		domain.Proposal{ActionType: domain.ActionDisconnectResource, ResourceID: "wp1", ConnectionType: "coolant"},
		baseState(degradedPump, 2), 5)
	if !v.Passed {
		t.Fatalf("disconnecting a degraded last pump should pass; got %q", v.Reason)
	}
}
