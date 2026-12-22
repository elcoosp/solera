#!/bin/sh
# Run the Solera microbenchmarks with allocation stats.
# Compare two runs with benchstat for before/after flamegraph-style analysis.
set -eu
go test -buildvcs=false -bench=. -benchmem -run=^$ ./internal/pool/
