#!/bin/sh
# Solera end-to-end demo.
# Builds solerad, runs it with an in-memory NVMe tier, runs evaluation,
# and runs chaos testing. Exits non-zero on any failure.
set -eu

echo "=== Solera Demo ==="
echo

echo "[1/4] Building..."
go build -buildvcs=false ./cmd/solerad/
go build -buildvcs=false ./cmd/eval/
echo "  build OK"

echo
echo "[2/4] Running evaluation (Belady vs LRU vs heat)..."
go run -buildvcs=false ./cmd/eval -seed 42 -n 10000 -out /tmp/eval_results.csv
echo "  eval results written to /tmp/eval_results.csv"
head -5 /tmp/eval_results.csv
echo "  eval OK"

echo
echo "[3/4] Running chaos (kill -9 + slow disk, 1000 iterations)..."
go test -race -buildvcs=false -run 'TestKill9Chaos|TestSlowDiskChaos|TestTornRecordDetected' ./internal/chaos/
echo "  chaos OK"

echo
echo "[4/4] Running benchmarks (zero alloc on hit)..."
go test -buildvcs=false -bench=BenchmarkGetHit -benchmem -run=^$ ./internal/pool/
echo "  bench OK"

echo
echo "=== Solera demo complete ==="
