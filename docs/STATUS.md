# Solera — Hardening Status

Ratchet source of truth: `milestones/SO-P*.md` front matter.
Generated machine-readable copy: `docs/status.json` (`go run ./cmd/status`).
Findings ledger: `docs/AUDIT.md`.

## Phase status

| Gate | Scope | State |
|---|---|---|
| G0 | P0 verification & truth (SO-P0-01..03) | **done** |
| G1 | P1 core invariants I1/I4/I5 (SO-P1-01..04) | **done** |
| G2 | P2 device & IO truth (SO-P2-01..03) | **done** |
| G3 | P3 server & client (SO-P3-01..02) | **done** |
| G4 | P4 performance evidence (SO-P4-01..03) | **done** |
| G5 | P5 chaos, soak, security (SO-P5-01..03) | **done** |
| G6 | P6 release (SO-P6-01..02, SO-P6-03) | **done** |
| G7 | P7 pipeline-hardening pass (SO-P7-01..07) | **done** |

## Invariant gates

| Invariant | Gate | State |
|---|---|---|
| I1 EXCLUSIVE | `TestExclusiveInvariant`, `TestExclusiveModel`, `TestDoublePinRelease` | GREEN |
| I2 NO-LOSS | `TestAckedPutIsFsynced`, `TestAckedPutSurvivesRestart`, `TestCrashMatrix` | GREEN |
| I3 ZERO-ALLOC | `TestZeroAllocGet`, `TestGetZeroAllocs` | GREEN |
| I4 GC-SAFE | `TestGCOutputDeterministic`, `TestGCInterleavedWithReadsAndAppends` | GREEN |
| I5 ORDER | `TestRebuildDeterministic`, `TestGCOutputDeterministic`, `TestEvalReproducible` | GREEN |
| I6 ISOLATION | documented single-tenant (`docs/SECURITY.md`) | DOC |

All P0 red gates are green. `go test -race ./...` passes; `make check` runs
gofmt/vet/staticcheck/golangci-lint/tests/gates/govulncheck.

## Gap closure (SO-P6-03)

| Gap | Resolution |
|---|---|
| mover log compaction | automatic on `ErrFull` (`Segment.Rewrite`, `TestLogCompactionOnFull`) |
| per-client rate limiting | opt-in token bucket (`-conn-rate`, `-conn-burst`, `TestPerConnectionRateLimit`) |
| Linux O_DIRECT / SO_PEERCRED | ran tests in `golang:1.27` linux/arm64 Docker: device, segment, solerad, mover all pass (`bench/raw/linux-docker.txt`) |
| 10-minute fuzz windows | proto 24.85M, segment 1.33M, index 8.99M, pool 17.5k, arena 5.44M execs — all PASS (`bench/raw/fuzz-10m.txt`) |
| soak | 10-minute run: 44.1M ops, 0 bad reads, FDs stable (`bench/raw/soak-10m.txt`) |
| flamegraph SVG | `bench/flamegraph-get.svg` (Graphviz installed) |

## P7 — adapted hardening pass (mapped from the stream-pipeline prompt)

The repository is a block cache, not a data pipeline; each requirement was
mapped to the engine and documented (`docs/BACKPRESSURE.md`,
`docs/CHECKPOINT_FORMAT.md`, `docs/SCHEMA_EVOLUTION.md`, `docs/PURITY.md`,
`docs/ERRORS.md`):

- backpressure → typed `ErrBackpressure` / `OpBackpressure` + metrics counters
- checkpointing → atomic snapshot package + WAL-tail recovery
- exactly-once → idempotent `Put`, last-write-wins replay, tombstones, LSN offsets
- DLQ → durable bounded quarantine for corrupt log records (GC + replay)
- resource limits → `-mem-limit` sampler, segment/DLQ quotas, bounded conns
- purity → pure policy/eval/trace contracts + determinism tests
- schema evolution → v2 record format, reserved-bit rejection, vectors gate
- lineage → 16-byte trace ID per record + OTel span attribute + stage latency
- error taxonomy → `internal/soleraerr` sentinels mapped to wire ops + metrics
- claims → throughput ≥100K rec/s and p99 <10 ms gated by `cmd/claims` in CI

## Still not executed

- 24 h soak duration: the 10-minute equivalent ran; the 24 h wall-clock run is
  the only roadmap item not executed end to end (`go run ./cmd/soak -duration=24h`).
