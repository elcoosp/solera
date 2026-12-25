#!/bin/sh
# Run the microbenchmarks and record every number in bench/ledger.jsonl.
# Each row carries the commit, Go toolchain, hardware, exact command, raw output
# path, metric and value. Every number quoted in the README must come from here.
set -eu

COMMIT="$(git rev-parse --short HEAD)"
GOV="$(go version | awk '{print $3}')"
HW="$(uname -srm)"
if command -v sysctl >/dev/null 2>&1; then
    CPU="$(sysctl -n machdep.cpu.brand_string 2>/dev/null || true)"
    [ -n "$CPU" ] && HW="$HW $CPU"
fi
RAW="bench/raw/bench-${COMMIT}.txt"
mkdir -p bench/raw
go test -run='^$' -bench=. -benchmem -count=3 ./internal/pool/ ./internal/mover/ > "$RAW" 2>&1

# Aggregate the median-ish (first) observation per benchmark/metric.
awk -v commit="$COMMIT" -v gov="$GOV" -v hw="$HW" -v raw="$RAW" '
/^Benchmark/ {
    name = $1
    sub(/-[0-9]+$/, "", name)
    ns = ""; b = ""; a = ""
    for (i = 1; i <= NF; i++) {
        if ($(i+1) == "ns/op")     { ns = $i }
        if ($(i+1) == "B/op")      { b  = $i }
        if ($(i+1) == "allocs/op") { a  = $i }
    }
    if (name in seen) next
    seen[name] = 1
    printf("{\"commit\":\"%s\",\"go\":\"%s\",\"hardware\":\"%s\",\"cmd\":\"go test -bench=. -benchmem ./internal/pool/ ./internal/mover/\",\"raw_path\":\"%s\",\"benchmark\":\"%s\",\"metric\":\"ns/op\",\"value\":%s}\n", commit, gov, hw, raw, name, ns)
    printf("{\"commit\":\"%s\",\"go\":\"%s\",\"hardware\":\"%s\",\"cmd\":\"go test -bench=. -benchmem ./internal/pool/ ./internal/mover/\",\"raw_path\":\"%s\",\"benchmark\":\"%s\",\"metric\":\"B/op\",\"value\":%s}\n", commit, gov, hw, raw, name, b)
    printf("{\"commit\":\"%s\",\"go\":\"%s\",\"hardware\":\"%s\",\"cmd\":\"go test -bench=. -benchmem ./internal/pool/ ./internal/mover/\",\"raw_path\":\"%s\",\"benchmark\":\"%s\",\"metric\":\"allocs/op\",\"value\":%s}\n", commit, gov, hw, raw, name, a)
    if (name == "BenchmarkPipelineThroughput" && ns > 0) {
        printf("{\"commit\":\"%s\",\"go\":\"%s\",\"hardware\":\"%s\",\"cmd\":\"go test -bench=. -benchmem ./internal/pool/ ./internal/mover/\",\"raw_path\":\"%s\",\"benchmark\":\"%s\",\"metric\":\"records_per_sec\",\"value\":%.0f}\n", commit, gov, hw, raw, name, 1000000000 / ns)
    }
}' "$RAW" >> bench/ledger.jsonl

echo "[ledger] appended $(wc -l < "$RAW" | tr -d ' ') raw lines from $RAW to bench/ledger.jsonl"
