package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"dcts/internal/domain"
	"dcts/internal/store"
	"dcts/internal/trace"
)

// --- telemetry ingest (write path) ---------------------------------------

type telemetryReq struct {
	MetricType string   `json:"metric_type"`
	Value      *float64 `json:"value"`
	Unit       string   `json:"unit"`
	Timestamp  string   `json:"timestamp"`
}

func (a *API) postTelemetry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req telemetryReq
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	if !domain.ValidMetric(req.MetricType) {
		writeErr(w, http.StatusBadRequest, "invalid_metric_type",
			"metric_type must be one of: temperature, humidity, airflow, vibration, power")
		return
	}
	if req.Value == nil {
		writeErr(w, http.StatusBadRequest, "invalid_value", "value is required and must be numeric")
		return
	}
	ts, err := time.Parse(time.RFC3339, req.Timestamp)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_timestamp", "timestamp must be ISO 8601")
		return
	}
	if ts.After(time.Now().Add(5 * time.Minute)) {
		writeErr(w, http.StatusBadRequest, "invalid_timestamp", "timestamp is in the future")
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

	seq, err := a.store.AppendEvent(r.Context(), domain.Event{
		AssetID: id, MetricType: req.MetricType, Value: *req.Value,
		Unit: req.Unit, TraceID: trace.TraceID(r.Context()), EventTS: ts,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"event_id": "evt-" + itoa(int(seq)), "asset_id": id,
		"status": "appended", "sequence_id": seq,
	})
}

// --- twin (read path) -----------------------------------------------------

func (a *API) getTwin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := a.store.GetTwin(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if t == nil {
		writeErr(w, http.StatusNotFound, "asset_not_found", "asset_id '"+id+"' does not exist")
		return
	}
	c, _ := a.store.Constraints(r.Context(), id, t.Type)
	resp := map[string]any{
		"asset_id":               t.AssetID,
		"type":                   t.Type,
		"location":               t.Location,
		"current_metrics":        t.Metrics.CurrentView(),
		"last_updated_timestamp": t.LastUpdated,
		"constraints": map[string]any{
			"temp_max_c":       c.TempMaxC,
			"humidity_max_pct": c.HumidityMaxPct,
			"power_max_kw":     c.PowerMaxKW,
			"pue_target":       c.PUETarget,
		},
		"window_state": map[string]any{
			"points_in_window": t.PointsInWindow,
			"window_full_at":   a.windowSize,
			"is_dirty":         t.IsDirty,
		},
	}
	if topo, err := a.store.Topology(r.Context(), id); err == nil &&
		(len(topo.Connected) > 0 || len(topo.Available) > 0) {
		resp["topology"] = topologyView(topo)
	}
	if qBool(r, "include_history") {
		hist, _ := a.store.History(r.Context(), id, qInt(r, "lookback_minutes", 30), 200)
		resp["history_last_30m"] = hist
	}
	if qBool(r, "include_last_analysis") {
		if _, cmds, _ := a.store.ListAnalyses(r.Context(), id, "", 1, 0); len(cmds) > 0 {
			resp["last_analysis"] = toAnalysis(cmds[0])
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *API) getTwins(w http.ResponseWriter, r *http.Request) {
	twins, err := a.store.ListTwins(r.Context(), qBool(r, "only_dirty"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	out := make([]map[string]any, 0, len(twins))
	for _, t := range twins {
		out = append(out, map[string]any{
			"asset_id":               t.AssetID,
			"type":                   t.Type,
			"location":               t.Location,
			"current_metrics":        t.Metrics.CurrentView(),
			"last_updated_timestamp": t.LastUpdated,
			"is_dirty":               t.IsDirty,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"timestamp": time.Now().UTC(), "assets": out,
	})
}

// --- analyses -------------------------------------------------------------

func (a *API) getAnalyses(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	limit, offset := qInt(r, "limit", 20), qInt(r, "offset", 0)
	total, cmds, err := a.store.ListAnalyses(r.Context(), id, r.URL.Query().Get("status"), limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	analyses := make([]map[string]any, 0, len(cmds))
	for _, c := range cmds {
		analyses = append(analyses, toAnalysis(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"asset_id": id, "total_count": total,
		"page":     map[string]int{"offset": offset, "limit": limit},
		"analyses": analyses,
	})
}

// toAnalysis maps an action_command row to the analysis view (api.md §5).
func toAnalysis(c store.Command) map[string]any {
	return map[string]any{
		"analysis_id":               c.AnalysisID,
		"timestamp":                 c.CreatedAt,
		"cycle_duration_seconds":    c.CycleSeconds,
		"llm_turns":                 c.LLMTurns,
		"proposed_action":           rawOrNil(c.ProposedAction),
		"physics_simulation_result": rawOrNil(c.PhysicsVerdict),
		"verdict":                   map[string]any{"status": c.Status, "reason": c.RejectionReason},
		"dispatched_at":             c.DispatchedAt,
	}
}

func rawOrNil(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return json.RawMessage(b)
}

// --- asset registry -------------------------------------------------------

func (a *API) listAssets(w http.ResponseWriter, r *http.Request) {
	assets, err := a.store.ListAssets(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if assets == nil {
		assets = []domain.Asset{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(assets), "assets": assets})
}

func (a *API) createAsset(w http.ResponseWriter, r *http.Request) {
	var asset domain.Asset
	if err := decode(r, &asset); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	if asset.ID == "" || asset.Type == "" || asset.Location == "" {
		writeErr(w, http.StatusBadRequest, "invalid_body", "asset_id, type and location are required")
		return
	}
	if err := a.store.CreateAsset(r.Context(), asset); err != nil {
		var pgErr *pgconn.PgError
		switch {
		case errors.As(err, &pgErr) && pgErr.Code == "23505":
			writeErr(w, http.StatusConflict, "asset_already_exists",
				"asset_id '"+asset.ID+"' is already registered")
		case errors.As(err, &pgErr) && pgErr.Code == "23514":
			writeErr(w, http.StatusBadRequest, "invalid_body",
				"asset_id must match ^[a-z0-9-]+$")
		default:
			writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"asset_id": asset.ID, "created_at": time.Now().UTC(),
	})
}

func (a *API) deleteAsset(w http.ResponseWriter, r *http.Request) {
	ok, err := a.store.DeleteAsset(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "asset_not_found", "asset does not exist")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- action commands (operator review) -----------------------------------

func (a *API) listCommands(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := qInt(r, "limit", 20), qInt(r, "offset", 0)
	total, cmds, err := a.store.ListCommands(r.Context(), q.Get("status"), q.Get("asset_id"), limit, offset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if cmds == nil {
		cmds = []store.Command{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":    total,
		"page":     map[string]int{"offset": offset, "limit": limit},
		"commands": cmds,
	})
}

func (a *API) approveCommand(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Notes string `json:"notes"`
	}
	_ = decode(r, &body)
	ok, err := a.store.Approve(r.Context(), id, body.Notes)
	resp := map[string]any{
		"command_id": id, "status": "Approved",
		"dispatched_at": time.Now().UTC(), "notes": body.Notes,
	}
	// A connect/disconnect command only changes status on approval — the graph itself is
	// actuated here, so approving from the UI actually wires (or unwires) the resource.
	if err == nil && ok {
		if cmd, e := a.store.GetCommand(r.Context(), id); e == nil && cmd != nil {
			if aerr := a.actuateApproved(r.Context(), *cmd); aerr != nil {
				resp["actuation_warning"] = aerr.Error()
				a.log.Warn("approved command actuation failed", "command", id, "err", aerr)
			}
		}
	}
	a.finishReview(w, r, id, ok, err, resp)
}

func (a *API) rejectCommand(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decode(r, &body)
	ok, err := a.store.Reject(r.Context(), id, body.Reason)
	a.finishReview(w, r, id, ok, err, map[string]any{
		"command_id": id, "status": "Rejected",
		"reason": body.Reason, "rejected_at": time.Now().UTC(),
	})
}

// finishReview centralises the not-found / not-pending / error branches (DRY).
func (a *API) finishReview(w http.ResponseWriter, r *http.Request, id string, ok bool, err error, body map[string]any) {
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	if !ok {
		// Either the command doesn't exist or it isn't Pending.
		if cmd, _ := a.store.GetCommand(r.Context(), id); cmd == nil {
			writeErr(w, http.StatusNotFound, "command_not_found", "no such command")
		} else {
			writeErr(w, http.StatusConflict, "command_not_pending",
				"command is not in Pending status")
		}
		return
	}
	writeJSON(w, http.StatusOK, body)
}
