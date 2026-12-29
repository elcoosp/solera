#!/bin/sh
# Interleaved ABBA benchmark: compares two git refs with the sequence
# A, B, B, A repeated for N pairs, so drift in host load affects both arms
# equally. Host load averages are recorded per run. Results are fed to benchstat.
#
# Usage: ./bench/abba.sh <refA> <refB> [pairs]
# Env:   BENCHRE (default .)   BENCHTIME (default 1s)
set -eu

A="${1:?usage: abba.sh <refA> <refB> [pairs]}"
B="${2:?usage: abba.sh <refA> <refB> [pairs]}"
PAIRS="${3:-5}"
BENCHRE="${BENCHRE:-.}"
BENCHTIME="${BENCHTIME:-1s}"

REPO="$(git rev-parse --show-toplevel)"
RAW="$REPO/bench/raw"
mkdir -p "$RAW"
OUTA="$RAW/abba-a.txt"
OUTB="$RAW/abba-b.txt"
LOAD="$RAW/abba-load.txt"
: > "$OUTA"
: > "$OUTB"
: > "$LOAD"

WORK="$(mktemp -d)"
git -C "$REPO" worktree add --detach "$WORK/a" "$A" >/dev/null 2>&1
git -C "$REPO" worktree add --detach "$WORK/b" "$B" >/dev/null 2>&1
cleanup() {
    git -C "$REPO" worktree remove --force "$WORK/a" >/dev/null 2>&1 || true
    git -C "$REPO" worktree remove --force "$WORK/b" >/dev/null 2>&1 || true
    rm -rf "$WORK"
}
trap cleanup EXIT

run() { # dir outfile label
    load="$(uptime | sed -n 's/.*load averages*: //p')"
    printf '# %s load=%s\n' "$3" "$load" >> "$LOAD"
    ( cd "$1" && go test -run='^$' -bench="$BENCHRE" -benchtime="$BENCHTIME" -benchmem -count=1 ./internal/pool/ ./internal/mover/ ) |
        grep '^Benchmark' >> "$2" || true
}

pair=1
while [ "$pair" -le "$PAIRS" ]; do
    run "$WORK/a" "$OUTA" "pair$pair A"
    run "$WORK/b" "$OUTB" "pair$pair B"
    run "$WORK/b" "$OUTB" "pair$pair B"
    run "$WORK/a" "$OUTA" "pair$pair A"
    pair=$((pair + 1))
done

echo "[abba] raw: $OUTA $OUTB ; host load: $LOAD"
BENCHSTAT="$(command -v benchstat || true)"
if [ -z "$BENCHSTAT" ] && [ -x "$(go env GOPATH)/bin/benchstat" ]; then
    BENCHSTAT="$(go env GOPATH)/bin/benchstat"
fi
if [ -n "$BENCHSTAT" ]; then
    "$BENCHSTAT" "$OUTA" "$OUTB"
else
    echo "[abba] benchstat not found; install with: go install golang.org/x/perf/cmd/benchstat@latest"
fi
