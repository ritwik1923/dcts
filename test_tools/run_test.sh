#!/bin/bash
# Quick test runner for Phase 1

set -e

ASSETS=${1:-5}
DURATION=${2:-60}
RPS=${3:-25}
BASE_URL=${4:-http://localhost:8080}

echo "Starting Phase 1 test data generator..."
echo "Assets: $ASSETS"
echo "Duration: $DURATION seconds"
echo "Target RPS: $RPS"
echo "Backend: $BASE_URL"
echo ""

python3 "$(dirname "$0")/test_data_generator.py" \
  --assets "$ASSETS" \
  --duration "$DURATION" \
  --rps "$RPS" \
  --base-url "$BASE_URL" \
  --verify
