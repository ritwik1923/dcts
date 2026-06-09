// Package config holds env-driven settings. Fleet size, worker-pool size, and the
// analysis timing budget are configuration, not code (docs/phase1/architecture.md §6),
// so scaling up/down needs no recompile.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL string
	HTTPAddr    string

	// Projector tails the events table on this interval, up to BatchSize rows.
	ProjectorPoll time.Duration
	BatchSize     int

	// Analysis: a window fills at WindowSize points; the scheduler coalesces per asset.
	WindowSize    int
	SchedulerPoll time.Duration
	WorkerPool    int // 0 => size to the current fleet at startup
	MaxTurns      int

	// Timing budget (ai-react.md §4). Production targets ~30s LLM + ~20s sim; the
	// latency knobs default to 0 so dev/CI runs are fast. Timeouts bound a hung call.
	LLMLatency time.Duration
	SimLatency time.Duration
	LLMTimeout time.Duration
	SimTimeout time.Duration

	// LLM seam: "fake" (deterministic, offline) or "mistral".
	LLMProvider   string
	LLMModel      string
	MistralAPIKey string
}

func Load() Config {
	loadDotEnv(".env") // populate process env from .env (does not override real env)

	// Default to Mistral when a key is present and the provider wasn't pinned.
	provider := env("LLM_PROVIDER", "")
	if provider == "" {
		if os.Getenv("MISTRAL_API_KEY") != "" {
			provider = "mistral"
		} else {
			provider = "fake"
		}
	}
	// The LLM model label: explicit LLM_MODEL wins, else MISTRAL_MODEL, else a default.
	model := env("LLM_MODEL", env("MISTRAL_MODEL", "mistral-small-latest"))

	return Config{
		LLMProvider:   provider,
		LLMModel:      model,
		MistralAPIKey: os.Getenv("MISTRAL_API_KEY"),
		DatabaseURL:   env("DATABASE_URL", "postgres://dcts:dcts@localhost:5432/dcts"),
		HTTPAddr:      env("HTTP_ADDR", ":8080"),
		ProjectorPoll: msDur("PROJECTOR_POLL_MS", 200),
		BatchSize:     envInt("PROJECTOR_BATCH", 1000),
		WindowSize:    envInt("WINDOW_SIZE", 30),
		SchedulerPoll: msDur("SCHEDULER_POLL_MS", 100),
		WorkerPool:    envInt("WORKER_POOL_SIZE", 0),
		MaxTurns:      envInt("MAX_TURNS", 3),
		LLMLatency:    msDur("LLM_LATENCY_MS", 0),
		SimLatency:    msDur("SIM_LATENCY_MS", 0),
		LLMTimeout:    msDur("LLM_TIMEOUT_MS", 30000),
		SimTimeout:    msDur("SIM_TIMEOUT_MS", 20000),
	}
}

// loadDotEnv reads simple KEY=VALUE lines from path into the process environment.
// Real environment variables always win (never overridden), so it's safe in CI.
func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, ok := os.LookupEnv(k); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func msDur(k string, defMS int) time.Duration {
	return time.Duration(envInt(k, defMS)) * time.Millisecond
}
