// Package api exposes the Phase 1 REST surface (docs/phase1/api.md) over net/http.
// Handlers stay thin: validate, call store/projector/scheduler, shape JSON.
package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"dcts/internal/projector"
	"dcts/internal/scheduler"
	"dcts/internal/store"
	"dcts/internal/trace"
)

type API struct {
	store      *store.Store
	proj       *projector.Projector
	sched      *scheduler.Scheduler
	windowSize int
	log        *slog.Logger
	replays    sync.Map // taskID -> *replayTask
	replayN    atomic.Int64
}

func New(s *store.Store, p *projector.Projector, sch *scheduler.Scheduler, windowSize int, log *slog.Logger) *API {
	return &API{store: s, proj: p, sched: sch, windowSize: windowSize, log: log}
}

// Handler wires routes (Go 1.22 method+path patterns — no router dependency). The
// same REST API is served both un-prefixed (back-compat: test_tools, sensors) and
// under /api (the frontend's base path); everything else falls through to the
// embedded React dashboard (frontend-plan.md §"Backend Changes Required").
func (a *API) Handler() http.Handler {
	apiMux := http.NewServeMux()
	a.routes(apiMux)

	root := http.NewServeMux()
	a.routes(root) // un-prefixed, for existing clients
	root.Handle("/api/", http.StripPrefix("/api", apiMux))
	root.Handle("/", spa()) // embedded SPA + static assets (most general pattern)

	return cors(logging(a.log, root))
}

// routes registers the REST surface onto mux (called for both the root and /api mux).
func (a *API) routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /assets/{id}/telemetry", a.postTelemetry)
	mux.HandleFunc("GET /assets/{id}/twin", a.getTwin)
	mux.HandleFunc("GET /assets/{id}/topology", a.getTopology)
	mux.HandleFunc("POST /assets/{id}/topology", a.setTopology)
	mux.HandleFunc("DELETE /assets/{id}/topology/{supplyId}", a.deleteTopologyEdge)
	mux.HandleFunc("GET /topology", a.getDataCenter)
	mux.HandleFunc("GET /twins", a.getTwins)
	mux.HandleFunc("GET /assets/{id}/analyses", a.getAnalyses)
	mux.HandleFunc("GET /assets", a.listAssets)
	mux.HandleFunc("POST /assets", a.createAsset)
	mux.HandleFunc("DELETE /assets/{id}", a.deleteAsset)
	mux.HandleFunc("GET /action_commands", a.listCommands)
	mux.HandleFunc("POST /action_commands/{id}/approve", a.approveCommand)
	mux.HandleFunc("POST /action_commands/{id}/reject", a.rejectCommand)
	mux.HandleFunc("GET /health", a.health)
	mux.HandleFunc("GET /debug/projector_cursor", a.cursor)
	mux.HandleFunc("POST /debug/replay", a.startReplay)
	mux.HandleFunc("GET /debug/replay/{task_id}", a.replayStatus)
	// Demo helper: send fake telemetry without a sensor (frontend-plan.md §Test Endpoints).
	mux.HandleFunc("POST /test/telemetry/{id}", a.postTelemetry)
}

// --- helpers --------------------------------------------------------------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errCode, details string) {
	writeJSON(w, code, map[string]string{"error": errCode, "details": details})
}

func decode(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(v)
}

func qInt(r *http.Request, key string, def int) int {
	if s := r.URL.Query().Get(key); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
	}
	return def
}

func itoa(n int) string { return strconv.Itoa(n) }

func qBool(r *http.Request, key string) bool {
	v := r.URL.Query().Get(key)
	return v == "true" || v == "1"
}

// --- infra handlers -------------------------------------------------------

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	pg := "up"
	if _, err := a.store.Cursor(r.Context()); err != nil {
		pg = "down"
	}
	active, queued := a.sched.Stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "healthy",
		"timestamp": time.Now().UTC(),
		"components": map[string]any{
			"postgres":  pg,
			"projector": "running",
			"analysis_pool": map[string]any{
				"active_workers": active,
				"queue_depth":    queued,
			},
		},
	})
}

func (a *API) cursor(w http.ResponseWriter, r *http.Request) {
	cur, err := a.store.Cursor(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database_error", err.Error())
		return
	}
	latest, _ := a.store.MaxEventID(r.Context())
	lag := latest - cur
	if lag < 0 {
		lag = 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"last_processed_event_id": cur,
		"as_of_timestamp":         time.Now().UTC(),
		"lag_vs_latest_event": map[string]any{
			"event_count":      lag,
			"estimated_lag_ms": lag * 8, // rough: ~8ms/event drain at this scale
		},
	})
}

type replayTask struct {
	ID        string `json:"task_id"`
	Status    string `json:"status"`
	Processed int    `json:"events_processed"`
	Err       string `json:"error,omitempty"`
}

func (a *API) startReplay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FromEventID int64 `json:"from_event_id"`
	}
	_ = decode(r, &body)
	id := "replay-" + itoa(int(a.replayN.Add(1)))
	task := &replayTask{ID: id, Status: "started"}
	a.replays.Store(id, task)
	// Run in the background; the cursor-tail fold is idempotent so this is safe.
	go func() {
		n, err := a.proj.Replay(context.Background(), body.FromEventID)
		task.Processed = n
		if err != nil {
			task.Status, task.Err = "failed", err.Error()
			return
		}
		task.Status = "complete"
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id": id, "status": "started",
		"message": "Replaying events; this may take a moment.",
	})
}

func (a *API) replayStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("task_id")
	v, ok := a.replays.Load(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "task_not_found", "no such replay task")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func logging(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceID := r.Header.Get("X-Correlation-ID")
		if traceID == "" {
			traceID = trace.NewID()
		}

		ctxLog := log.With("trace_id", traceID)
		ctx := trace.WithTraceID(trace.WithLogger(r.Context(), ctxLog), traceID)
		r = r.WithContext(ctx)

		sw := &statusWriter{ResponseWriter: w, code: 200}
		start := time.Now()
		next.ServeHTTP(sw, r)
		if sw.code >= 500 {
			ctxLog.Warn("request", "method", r.Method, "path", r.URL.Path,
				"status", sw.code, "ms", time.Since(start).Milliseconds())
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }
