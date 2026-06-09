package api

import (
	"context"
	"encoding/json"
	"net/http"

	"dcts/internal/domain"
	"dcts/internal/store"
)

// actuateApproved applies the graph change for an operator-approved topology command:
// connect_resource wires the resource (activating an existing backup edge or creating one
// if the supply asset exists but wasn't pre-wired); disconnect_resource puts the edge on
// standby. Without this, approving a Pending connect/disconnect would mark it Approved but
// never actually move the edge.
func (a *API) actuateApproved(ctx context.Context, cmd store.Command) error {
	var pa struct {
		ActionType     string `json:"action_type"`
		ResourceID     string `json:"resource_id"`
		ConnectionType string `json:"connection_type"`
	}
	if len(cmd.ProposedAction) == 0 {
		return nil
	}
	_ = json.Unmarshal(cmd.ProposedAction, &pa)
	if !domain.Topological(pa.ActionType) || pa.ResourceID == "" {
		return nil
	}
	if pa.ActionType == domain.ActionDisconnectResource {
		return a.store.DisconnectResource(ctx, cmd.AssetID, pa.ResourceID)
	}
	return a.store.ConnectResource(ctx, cmd.AssetID, pa.ResourceID, pa.ConnectionType)
}

// topologyView shapes a resource graph for the API (current_metrics per supply node).
func topologyView(t domain.Topology) map[string]any {
	node := func(n domain.SupplyNode) map[string]any {
		return map[string]any{
			"asset_id":        n.ID,
			"type":            n.Type,
			"connection_type": n.ConnectionType,
			"active":          n.Active,
			"current_metrics": n.Metrics.CurrentView(),
		}
	}
	conn := make([]map[string]any, 0, len(t.Connected))
	for _, n := range t.Connected {
		conn = append(conn, node(n))
	}
	avail := make([]map[string]any, 0, len(t.Available))
	for _, n := range t.Available {
		avail = append(avail, node(n))
	}
	return map[string]any{"connected": conn, "available": avail}
}

// getDataCenter returns the whole resource graph in one payload: every twin (with its
// current metrics + dirty flag), all edges, and recent action commands — enough for the
// dashboard to draw a live, animated orchestration view.
func (a *API) getDataCenter(w http.ResponseWriter, r *http.Request) {
	twins, err := a.store.ListTwins(r.Context(), false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	nodes := make([]map[string]any, 0, len(twins))
	for _, t := range twins {
		nodes = append(nodes, map[string]any{
			"asset_id":        t.AssetID,
			"type":            t.Type,
			"location":        t.Location,
			"current_metrics": t.Metrics.CurrentView(),
			"is_dirty":        t.IsDirty,
		})
	}
	edges, err := a.store.AllEdges(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if edges == nil {
		edges = []store.Edge{}
	}
	_, cmds, err := a.store.ListCommands(r.Context(), "", "", 25, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if cmds == nil {
		cmds = []store.Command{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":    nodes,
		"edges":    edges,
		"commands": cmds,
	})
}

func (a *API) getTopology(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	asset, err := a.store.GetAsset(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if asset == nil {
		writeErr(w, http.StatusNotFound, "asset_not_found", "asset_id '"+id+"' does not exist")
		return
	}
	topo, err := a.store.Topology(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	resp := topologyView(topo)
	resp["target"] = map[string]any{"asset_id": asset.ID, "type": asset.Type, "location": asset.Location}
	writeJSON(w, http.StatusOK, resp)
}

// setTopology registers/updates the baseline graph: a list of edges from this target
// to its supply nodes. Upserts are idempotent (UI-driven baseline configuration).
func (a *API) setTopology(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Edges []struct {
			SupplyID       string `json:"supply_asset_id"`
			ConnectionType string `json:"connection_type"`
			Active         bool   `json:"active"`
		} `json:"edges"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	asset, err := a.store.GetAsset(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if asset == nil {
		writeErr(w, http.StatusNotFound, "asset_not_found", "asset_id '"+id+"' does not exist")
		return
	}
	for _, e := range body.Edges {
		if e.SupplyID == "" || (e.ConnectionType != "coolant" && e.ConnectionType != "power") {
			writeErr(w, http.StatusBadRequest, "invalid_body",
				"each edge needs supply_asset_id and connection_type ('coolant'|'power')")
			return
		}
		if err := a.store.UpsertEdge(r.Context(), store.Edge{
			TargetID: id, SupplyID: e.SupplyID, ConnectionType: e.ConnectionType, Active: e.Active,
		}); err != nil {
			writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
			return
		}
	}
	topo, _ := a.store.Topology(r.Context(), id)
	writeJSON(w, http.StatusOK, topologyView(topo))
}

// deleteTopologyEdge unplugs one supply node from a target (removes the edge only; both
// assets remain). 204 on success, 404 if no such edge existed.
func (a *API) deleteTopologyEdge(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	supplyID := r.PathValue("supplyId")
	ok, err := a.store.DeleteEdge(r.Context(), id, supplyID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "edge_not_found",
			"no edge from '"+id+"' to '"+supplyID+"'")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
