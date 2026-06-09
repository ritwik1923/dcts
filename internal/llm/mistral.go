package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"dcts/internal/domain"
)

// Mistral implements domain.LLMClient with a real, bounded ReAct loop over Mistral's
// chat-completions tool-use API. The model observes the asset state, reasons, and
// calls the propose_action tool; the optimizer then runs the physics gate (the Act
// verdict it Observes). See docs/phase1/ai-react.md.
type Mistral struct {
	APIKey   string
	Model    string
	Endpoint string
	HTTP     *http.Client
}

func NewMistral(apiKey, model string) *Mistral {
	return &Mistral{
		APIKey:   apiKey,
		Model:    model,
		Endpoint: "https://api.mistral.ai/v1/chat/completions",
		HTTP:     &http.Client{}, // request lifetime is bounded by the caller's ctx
	}
}

// proposeActionTool is tool 2 from ai-react.md §2.
var proposeActionTool = tool{
	Type: "function",
	Function: toolFn{
		Name: "propose_action",
		Description: "Propose ONE control action for this asset. It will be simulated and " +
			"validated by a deterministic physics gate before any actuation, so it must " +
			"keep the asset within its stated constraints.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"asset_id": map[string]any{"type": "string"},
				"action_type": map[string]any{
					"type": "string",
					"enum": []string{
						// "set_airflow",
						"set_power_limit",
						"schedule_maintenance", "send_alert",
						"connect_resource", "disconnect_resource"},
				},
				"target_value": map[string]any{
					"type": "number",
					"description": "power limit in kW (set_power_limit) or maintenance schedule in hours (schedule_maintenance); " +
						"use 0 for send_alert and connect/disconnect_resource",
				},
				"severity": map[string]any{
					"type":        "string",
					"enum":        []string{"critical", "warning", "info"},
					"description": "required for send_alert: operator notification severity",
				},
				"resource_id": map[string]any{
					"type": "string",
					"description": "required for connect_resource/disconnect_resource: the supply node (pump/PDU) id. " +
						"MUST be one of the exact node ids listed in the resource graph — for connect_resource " +
						"choose from 'available (backup)'; for disconnect_resource choose from 'connected (active)'. " +
						"Never invent an id.",
				},
				"connection_type": map[string]any{
					"type":        "string",
					"enum":        []string{"coolant", "power"},
					"description": "required for connect_resource/disconnect_resource: the edge type",
				},
				"rationale": map[string]any{"type": "string"},
			},
			"required": []string{"asset_id", "action_type", "target_value", "rationale"},
		},
	},
}

func (m *Mistral) Reason(ctx context.Context, s domain.AssetState, maxTurns int) (domain.ReasoningResult, error) {
	if maxTurns < 1 {
		maxTurns = 1
	}
	messages := []chatMsg{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: observePrompt(s)},
	}

	for turn := 1; turn <= maxTurns; turn++ {
		choice := "auto"
		if turn == maxTurns { // force a decision on the final turn (bounded loop)
			choice = "any"
		}
		resp, err := m.call(ctx, chatReq{
			Model: m.Model, Messages: messages,
			Tools: []tool{proposeActionTool}, ToolChoice: choice, Temperature: 0.2,
		})
		if err != nil {
			return domain.ReasoningResult{}, err
		}
		if len(resp.Choices) == 0 {
			return domain.ReasoningResult{}, fmt.Errorf("mistral returned no choices")
		}
		msg := resp.Choices[0].Message

		if call, ok := findCall(msg.ToolCalls, "propose_action"); ok {
			var args proposeArgs
			if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
				// Malformed tool call: let the model see the error and retry next turn.
				messages = append(messages, msg, chatMsg{Role: "user",
					Content: "Your tool arguments were invalid JSON; call propose_action again."})
				continue
			}
			p := &domain.Proposal{
				ID: "prop-" + token(), AssetID: s.ID,
				ActionType: args.ActionType, TargetValue: args.TargetValue,
				Rationale:      strings.TrimSpace(args.Rationale),
				Severity:       args.Severity,
				ResourceID:     args.ResourceID,
				ConnectionType: args.ConnectionType,
			}
			return domain.ReasoningResult{Proposal: p, Turns: turn}, nil
		}

		// The model reasoned but did not act yet — record it and nudge for a decision.
		messages = append(messages, chatMsg{Role: "assistant", Content: msg.Content},
			chatMsg{Role: "user", Content: "Now decide and call propose_action."})
	}
	return domain.ReasoningResult{Proposal: nil, Turns: maxTurns}, nil
}

func (m *Mistral) call(ctx context.Context, body chatReq) (*chatResp, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.Endpoint, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.APIKey)

	res, err := m.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mistral http %d: %s", res.StatusCode, strings.TrimSpace(string(data)))
	}
	var out chatResp
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("mistral decode: %w", err)
	}
	return &out, nil
}

func findCall(calls []toolCall, name string) (toolCall, bool) {
	for _, c := range calls {
		if c.Function.Name == name {
			return c, true
		}
	}
	return toolCall{}, false
}

const systemPrompt = "You are the optimization agent for a data-center asset and its resource " +
	"graph. You run a ReAct loop: observe the asset's telemetry, constraints, and connected " +
	"supply nodes (water pumps over 'coolant' edges, PDUs over 'power' edges), reason about " +
	"anomalies or efficiency, then propose exactly one action by calling the propose_action " +
	"tool. To cool an overheating asset, connect an AVAILABLE coolant pump (connect_resource with its resource_id); never try to raise airflow, which is fixed and cannot be changed. Use set_power_limit to throttle power (a deterministic " +
	// "tool. Choose set_airflow or set_power_limit to actuate cooling/power (a deterministic " +
	"physics gate validates these against safe limits, so keep them bounded and incremental); " +
	"use connect_resource to activate an AVAILABLE backup supply node under load or for " +
	"failover, and disconnect_resource to detach a degraded or redundant one (pass its " +
	"resource_id and connection_type); use schedule_maintenance to flag a degraded supply node " +
	"for service; and use send_alert (severity critical/warning/info) to escalate anomalies to " +
	"operators. Prefer the single most useful action for the current state."

func observePrompt(s domain.AssetState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Asset %s (type=%s, location=%s)\n", s.ID, s.Type, s.Location)
	b.WriteString("Current metrics:\n")
	for _, def := range domain.Metrics {
		if c, ok := s.Metrics[def.Type]; ok {
			fmt.Fprintf(&b, "  - %s: %.2f %s\n", def.APIKey, c.V, def.Unit)
		}
	}
	c := s.Constraints
	fmt.Fprintf(&b, "Constraints: temp_max_c=%.1f, temp_min_c=%.1f, humidity_max_pct=%.1f, "+
		"power_max_kw=%.2f, airflow_max_m3_h=%.0f, pue_target=%.2f\n",
		c.TempMaxC, c.TempMinC, c.HumidityMaxPct, c.PowerMaxKW, c.AirflowMaxM3H, c.PUETarget)
	if len(s.Topology.Connected) > 0 || len(s.Topology.Available) > 0 {
		b.WriteString("Resource graph:\n")
		writeNodes(&b, "  connected (active)", s.Topology.Connected)
		writeNodes(&b, "  available (backup)", s.Topology.Available)
	}
	b.WriteString("Decide the single best action and call propose_action.")
	return b.String()
}

func writeNodes(b *strings.Builder, label string, nodes []domain.SupplyNode) {
	if len(nodes) == 0 {
		return
	}
	fmt.Fprintf(b, "%s:\n", label)
	for _, n := range nodes {
		fmt.Fprintf(b, "    - %s (%s, %s edge)", n.ID, n.Type, n.ConnectionType)
		if n.ConnectionType == "coolant" {
			fmt.Fprintf(b, " intake=%.0f outlet=%.0f L/min", n.Metrics.Val("water_intake", 0), n.Metrics.Val("water_outlet", 0))
		} else {
			fmt.Fprintf(b, " current=%.0f W", n.Metrics.Val("current_wattage", 0))
		}
		b.WriteString("\n")
	}
}

// --- Mistral chat API wire types ------------------------------------------

type chatReq struct {
	Model       string    `json:"model"`
	Messages    []chatMsg `json:"messages"`
	Tools       []tool    `json:"tools,omitempty"`
	ToolChoice  string    `json:"tool_choice,omitempty"`
	Temperature float64   `json:"temperature,omitempty"`
}

type chatResp struct {
	Choices []struct {
		Message chatMsg `json:"message"`
	} `json:"choices"`
}

type chatMsg struct {
	Role      string     `json:"role"`
	Content   string     `json:"content,omitempty"`
	ToolCalls []toolCall `json:"tool_calls,omitempty"`
}

type toolCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function fnCall `json:"function"`
}

type fnCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type tool struct {
	Type     string `json:"type"`
	Function toolFn `json:"function"`
}

type toolFn struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type proposeArgs struct {
	AssetID        string  `json:"asset_id"`
	ActionType     string  `json:"action_type"`
	TargetValue    float64 `json:"target_value"`
	Severity       string  `json:"severity"`
	ResourceID     string  `json:"resource_id"`
	ConnectionType string  `json:"connection_type"`
	Rationale      string  `json:"rationale"`
}
