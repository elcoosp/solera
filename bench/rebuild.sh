#!/bin/sh
# Rebuild Solera evaluation figures data and charts.
# One command rebuilds figures: runs eval (Belady/LRU/heat across capacities)
# then renders SVG figures (capacity vs hit ratio, capacity vs write amp).
# Usage: ./bench/rebuild.sh [seed] [events] [outdir]
# Outputs: eval_results.csv, figures/*.svg
set -eu

SEED="${1:-42}"
N="${2:-10000}"
OUT="${3:-eval_results.csv}"

echo "[rebuild] running eval (seed=$SEED n=$N) ..."
go run -buildvcs=false ./cmd/eval -seed "$SEED" -n "$N" -out "$OUT"
echo "  eval -> $OUT"

echo "[rebuild] rendering figures ..."
go run -buildvcs=false ./cmd/figures "$OUT" figures
echo "  figures -> figures/"

echo "[rebuild] complete: $OUT + figures/*.svg"
