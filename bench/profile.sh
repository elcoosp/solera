#!/bin/sh
# Collect all four pprof profile types from a running solerad metrics server.
# Usage: ./bench/profile.sh [addr] [outdir]
#   addr   - metrics HTTP address (default 127.0.0.1:2112)
#   outdir - output directory (default /tmp/solera-profiles)
# Collects: cpu (30s), heap, block, mutex profiles.
set -eu

ADDR="${1:-127.0.0.1:2112}"
OUTDIR="${2:-/tmp/solera-profiles}"
CPU_SECS="${3:-30}"

mkdir -p "$OUTDIR"

echo "[profile] collecting CPU profile (${CPU_SECS}s) from $ADDR ..."
curl -sS "http://$ADDR/debug/pprof/profile?seconds=$CPU_SECS" -o "$OUTDIR/cpu.pprof"

echo "[profile] collecting heap profile ..."
curl -sS "http://$ADDR/debug/pprof/heap" -o "$OUTDIR/heap.pprof"

echo "[profile] collecting block profile ..."
curl -sS "http://$ADDR/debug/pprof/block" -o "$OUTDIR/block.pprof"

echo "[profile] collecting mutex profile ..."
curl -sS "http://$ADDR/debug/pprof/mutex" -o "$OUTDIR/mutex.pprof"

echo "[profile] profiles written to $OUTDIR/"
ls -1 "$OUTDIR"
