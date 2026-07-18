// Package domain holds the core types and the seam interfaces. It depends on nothing
// else in the app, so every other package depends inward on it (DIP). The two genuine
// swap points from the design — the LLM and the physics gate — are interfaces here;
// Phase 2 replaces the implementations, not the callers.
package domain

import (
	"context"
	"time"
)

// Metric is the telemetry vocabulary. The events log stores bare Type names; the twin
// read model and API expose the unit-suffixed APIKey (docs/phase1/api.md §3).
type Metric struct {
	Type   string
	APIKey string
	Unit   string
}

var Metrics = []Metric{
	{"temperature", "temperature_c", "celsius"},
	{"humidity", "humidity_pct", "percent"},
	{"airflow", "airflow_m3_h", "m3/h"},
	{"vibration", "vibration_hz", "hz"},
	{"power", "power_kw", "kw"},
	{"workload", "workload_pct", "percent"},
	// Water-pump supply-node metrics (graph topology).
	{"water_intake", "water_intake_l_min", "l/min"},
	{"water_outlet", "water_outlet_l_min", "l/min"},
	{"water_capacity", "water_capacity_l_min", "l/min"},
	{"outlet_temp", "outlet_temp_c", "celsius"},
	// PDU supply-node metrics (graph topology).
	{"power_intake", "power_intake_w", "w"},
	{"power_outtake", "power_outtake_w", "w"},
	{"current_wattage", "current_wattage_w", "w"},
	{"power_capacity", "power_capacity_w", "w"},
}

var metricByType = func() map[string]Metric {
	m := make(map[string]Metric, len(Metrics))
	for _, x := range Metrics {
		m[x.Type] = x
	}
	return m
}()

// ValidMetric reports whether t is a known metric type.
func ValidMetric(t string) bool { _, ok := metricByType[t]; return ok }

// Cell is one folded metric value with its sensor timestamp (the JSONB unit).
type Cell struct {
	V  float64   `json:"v"`
	TS time.Time `json:"ts"`
}

// Metrics maps metric type -> latest folded value.
type StateMetrics map[string]Cell

// CurrentView projects the stored metrics into the API's flat current_metrics object.
func (m StateMetrics) CurrentView() map[string]*float64 {
	out := make(map[string]*float64, len(Metrics))
	for _, def := range Metrics {
		if c, ok := m[def.Type]; ok {
			v := c.V
			out[def.APIKey] = &v
		} else {
			out[def.APIKey] = nil
		}
	}
	return out
}

func (m StateMetrics) Val(metricType string, def float64) float64 {
	if c, ok := m[metricType]; ok {
		return c.V
	}
	return def
}

// Event is one appended telemetry reading (a row of the source-of-truth log).
type Event struct {
	ID         int64
	AssetID    string
	MetricType string
	Value      float64
	Unit       string
	TraceID    string // correlation ID for cross-boundary traceability
	EventTS    time.Time
}

type Asset struct {
	ID       string         `json:"asset_id"`
	Type     string         `json:"type"`
	Location string         `json:"location"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// Constraints are the asset's safe limits + simulator parameters (physics_models).
type Constraints struct {
	TempMaxC       float64 `json:"temp_max_c"`
	TempMinC       float64 `json:"-"`
	HumidityMaxPct float64 `json:"humidity_max_pct"`
	PowerMaxKW     float64 `json:"power_max_kw"`
	AirflowMaxM3H  float64 `json:"-"`
	CoolingRate    float64 `json:"-"`
	VibrationMaxHz float64 `json:"-"`
	PUETarget      float64 `json:"pue_target"`
	// Supply-node capacities (graph topology): a pump's max outlet, a PDU's max watts.
	WaterCapacityLMin float64 `json:"-"`
	PowerCapacityW    float64 `json:"-"`
}

// SupplyNode is one neighbour in an asset's resource graph (a pump or PDU), with its
// latest folded metrics so the LLM and gate can reason about supply health.
type SupplyNode struct {
	ID             string       `json:"asset_id"`
	Type           string       `json:"type"`
	ConnectionType string       `json:"connection_type"` // "coolant" | "power"
	Active         bool         `json:"active"`
	Metrics        StateMetrics `json:"-"`
}

// Degraded reports whether the node's output has collapsed relative to its intake — a
// pump's outlet (blockage / failing impeller) or a PDU's outtake (delivery fault). A
// degraded node isn't reliably serving, so it must be taken out of service and serviced.
func (n SupplyNode) Degraded() bool {
	inKey, outKey := "water_intake", "water_outlet"
	if n.ConnectionType == "power" {
		inKey, outKey = "power_intake", "power_outtake"
	}
	intake := n.Metrics.Val(inKey, 0)
	out := n.Metrics.Val(outKey, intake)
	return intake > 0 && out < 0.6*intake
}

// ConnectedByID returns the connected supply with the given id, if present.
func (t Topology) ConnectedByID(id string) (SupplyNode, bool) {
	for _, n := range t.Connected {
		if n.ID == id {
			return n, true
		}
	}
	return SupplyNode{}, false
}

// Topology is the target asset's resource graph: active supplies plus available
// (registered-but-inactive) backups. Populated only for target (server) assets.
type Topology struct {
	Connected []SupplyNode `json:"connected"`
	Available []SupplyNode `json:"available"`
}

// Backup returns the first inactive backup of the given connection type, if any.
func (t Topology) Backup(connType string) (SupplyNode, bool) {
	for _, n := range t.Available {
		if n.ConnectionType == connType {
			return n, true
		}
	}
	return SupplyNode{}, false
}

// Redundant returns a prunable active supply of the given connection type when more
// than one is connected (so one can be removed without losing the last supply).
func (t Topology) Redundant(connType string) (SupplyNode, bool) {
	var found []SupplyNode
	for _, n := range t.Connected {
		if n.ConnectionType == connType {
			found = append(found, n)
		}
	}
	if len(found) > 1 {
		return found[len(found)-1], true // newest-connected is the prunable backup
	}
	return SupplyNode{}, false
}

// Connected supply of a given connection type (first match), if any.
func (t Topology) ConnectedOf(connType string) (SupplyNode, bool) {
	for _, n := range t.Connected {
		if n.ConnectionType == connType {
			return n, true
		}
	}
	return SupplyNode{}, false
}

// ActiveCount counts connected supplies of a connection type.
func (t Topology) ActiveCount(connType string) int {
	n := 0
	for _, s := range t.Connected {
		if s.ConnectionType == connType {
			n++
		}
	}
	return n
}

// AssetState is the optimizer's Observe input.
type AssetState struct {
	Asset
	Metrics     StateMetrics
	LastUpdated time.Time
	Constraints Constraints
	Topology    Topology
}

// Proposal is the LLM's proposed control action.
type Proposal struct {
	ID          string  `json:"proposal_id"`
	AssetID     string  `json:"asset_id"`
	ActionType  string  `json:"action_type"`
	TargetValue float64 `json:"target_value"`
	Rationale   string  `json:"rationale"`
	// Severity applies to send_alert proposals: "critical" | "warning" | "info".
	Severity string `json:"severity,omitempty"`
	// ResourceID/ConnectionType apply to connect_resource / disconnect_resource: the
	// supply node (pump/PDU) to attach or detach and over which edge type.
	ResourceID     string `json:"resource_id,omitempty"`
	ConnectionType string `json:"connection_type,omitempty"`
}

// Action type vocabulary. Physical and topology actions go through the gate's forward
// model; advisory actions (maintenance, alerts) have no immediate physical effect.
const (
	// ActionSetAirflow         = "set_airflow"
	ActionSetPowerLimit      = "set_power_limit"
	ActionMaintenance        = "schedule_maintenance"
	ActionSendAlert          = "send_alert"
	ActionConnectResource    = "connect_resource"
	ActionDisconnectResource = "disconnect_resource"
)

// Advisory reports whether an action only notifies operators (no actuation).
// schedule_maintenance is advisory for the physics gate but is parked for human
// review by the optimizer (it is not auto-dispatched like send_alert).
func Advisory(actionType string) bool {
	return actionType == ActionMaintenance || actionType == ActionSendAlert
}

// Topological reports whether an action mutates the resource graph (edges).
func Topological(actionType string) bool {
	return actionType == ActionConnectResource || actionType == ActionDisconnectResource
}

// Verdict is the physics gate's output.
type Verdict struct {
	Passed     bool               `json:"pass"`
	Confidence float64            `json:"confidence"`
	Predicted  map[string]float64 `json:"predicted_state,omitempty"`
	Reason     string             `json:"reason,omitempty"`
	Violations []string           `json:"constraint_violations,omitempty"`
}

// ReasoningResult is the outcome of one bounded ReAct reasoning step.
type ReasoningResult struct {
	Proposal *Proposal
	Turns    int
}

// LLMClient is the reasoning seam (ai-react.md §9): fake today, any provider later.
type LLMClient interface {
	Reason(ctx context.Context, s AssetState, maxTurns int) (ReasoningResult, error)
}

// Simulator is the physics gate seam: in-process today, possibly a service later.
type Simulator interface {
	Simulate(ctx context.Context, p Proposal, s AssetState, minutes int) Verdict
}
