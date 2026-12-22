#!/bin/sh
# Generate flamegraph SVG from a CPU pprof profile.
# Usage: ./bench/flamegraph.sh <cpu.pprof> [binary] [out.svg]
#   cpu.pprof - CPU profile file (from bench/profile.sh)
#   binary    - solerad binary (default ./cmd/solerad/solerad or $PWD/solerad)
#   out.svg   - output SVG (default flamegraph.svg)
set -eu

PROFILE="${1:?usage: flamegraph.sh <cpu.pprof> [binary] [out.svg]}"
BINARY="${2:-./solerad}"
OUT="${3:-flamegraph.svg}"

if [ ! -f "$PROFILE" ]; then
    echo "error: profile not found: $PROFILE" >&2
    exit 1
fi

echo "[flamegraph] generating $OUT from $PROFILE using $BINARY ..."
go tool pprof -svg -sample_index=cpu -output="$OUT" "$BINARY" "$PROFILE"

echo "[flamegraph] written to $OUT"
