// Command dcts is the Phase 1 single-process digital twin: an HTTP API plus an
// in-process projector and analysis scheduler over one Postgres database — no Kafka,
// no Redis (docs/phase1/architecture.md). main wires the seams together (composition
// root) and owns startup/shutdown.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dcts/internal/api"
	"dcts/internal/config"
	"dcts/internal/llm"
	"dcts/internal/optimizer"
	"dcts/internal/physics"
	"dcts/internal/projector"
	"dcts/internal/scheduler"
	"dcts/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// --- store + schema ---------------------------------------------------
	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Init(ctx); err != nil {
		return err
	}

	// --- seams (DIP: swap via config, not code) ---------------------------
	llmClient, err := llm.New(cfg)
	if err != nil {
		return err
	}
	sim := physics.New(cfg.SimLatency)
	opt := optimizer.New(st, llmClient, sim, cfg.MaxTurns,
		cfg.LLMTimeout, cfg.SimTimeout, cfg.LLMModel, log)

	// Worker pool defaults to the current fleet size (architecture.md §6).
	workers := cfg.WorkerPool
	if workers == 0 {
		if n, _ := st.CountAssets(ctx); n > 0 {
			workers = n
		} else {
			workers = 5
		}
	}
	sched := scheduler.New(opt, workers, cfg.SchedulerPoll, log)
	proj := projector.New(st, sched.MarkDirty, cfg.ProjectorPoll, cfg.BatchSize, cfg.WindowSize, log)

	// --- background loops -------------------------------------------------
	go proj.Run(ctx)
	go sched.Run(ctx)
	log.Info("phase1 starting", "addr", cfg.HTTPAddr, "workers", workers,
		"llm", cfg.LLMProvider, "window", cfg.WindowSize)

	// --- HTTP server ------------------------------------------------------
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           api.New(st, proj, sched, cfg.WindowSize, log).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutCtx)
	}
}
