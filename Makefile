# Phase 1 — DCTS (Go backend + embedded React dashboard, single process)
.PHONY: help tidy web web-dev build run run-phase1 db-up db-down db-logs smoke test clean

DATABASE_URL ?= postgres://dcts:dcts@localhost:5432/dcts

help:
	@echo "make db-up        # start Postgres (docker compose)"
	@echo "make web          # build the React dashboard into internal/web/dist"
	@echo "make build        # build the frontend, then compile ./cmd/dcts (embeds the UI)"
	@echo "make run-phase1   # run the backend + dashboard on :8080"
	@echo "make web-dev      # run the Vite dev server on :5173 (proxies /api to :8080)"
	@echo "make smoke        # drive it with the test_tools load generator"

tidy:
	go mod tidy

# Build the React app; output goes to internal/web/dist (embedded by the Go binary).
web:
	cd web && npm install && npm run build

# Hot-reloading frontend dev server (run the backend separately with `make run-phase1`).
web-dev:
	cd web && npm run dev

build: web
	go build -o bin/dcts ./cmd/dcts

db-up:
	podman compose up -d postgres
	@echo "waiting for postgres..."
	@until podman compose exec -T postgres pg_isready -U dcts >/dev/null 2>&1; do sleep 1; done
	@echo "postgres ready on :5432"

db-down:
	podman compose down

db-logs:
	podman compose logs -f postgres

# The entrypoint referenced in docs/phase1/testing.md (CI: make run-phase1 &)
run-phase1 run:
	DATABASE_URL=$(DATABASE_URL) go run ./cmd/dcts

smoke:
	python3 test_tools/test_data_generator.py --assets 5 --duration 30 --rps 25 --verify

test:
	go test ./...

clean:
	rm -rf bin
