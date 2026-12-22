#!/bin/sh
# Run benchstat before/after comparison of Solera microbenchmarks.
# Usage: ./bench/compare.sh [before_tag] [after_tag]
#   before_tag - git ref for baseline (default HEAD~1)
#   after_tag  - git ref for comparison (default HEAD)
#
# Runs pool + mover benchmarks on each ref, saves raw output to
# bench/raw/, then runs benchstat to compare.
set -eu

BEFORE="${1:-HEAD~1}"
AFTER="${2:-HEAD}"
RAWDIR="bench/raw"
OUTBEFORE="$RAWDIR/before.txt"
OUTAFTER="$RAWDIR/after.txt"

mkdir -p "$RAWDIR"

run_ref() {
    local ref="$1"
    local out="$2"
    echo "[compare] checking out $ref ..."
    git checkout -q "$ref"
    echo "[compare] running benchmarks on $ref ..."
    go test -buildvcs=false -bench=. -benchmem -run=^$ ./internal/pool/ ./internal/mover/ > "$out" 2>&1
    echo "[compare] $ref done -> $out"
}

run_ref "$BEFORE" "$OUTBEFORE"
run_ref "$AFTER" "$OUTAFTER"

# Return to original branch.
git checkout -q -

echo "[compare] running benchstat ..."
if command -v benchstat >/dev/null 2>&1; then
    benchstat "$OUTBEFORE" "$OUTAFTER"
else
    echo "benchstat not found. Install with: go install golang.org/x/perf/cmd/benchstat@latest"
    echo "Raw outputs: $OUTBEFORE, $OUTAFTER"
fi
