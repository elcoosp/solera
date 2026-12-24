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
| G6 | P6 release (SO-P6-01..02) | **done** |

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

## Not verified (recorded honestly)

- 24 h soak: the harness is `cmd/soak -duration=24h`; a 30 s run is recorded
  (`bench/raw/soak.txt`), no 24 h row exists.
- 10-minute fuzz windows: nightly CI runs them; local runs of 10 s each are
  recorded in SO-P1-04.
- Linux O_DIRECT path: compiled and unit-covered only structurally on this
  macOS host (no Linux device available).
- Graphviz flamegraph SVG: `dot` is not installed here; `pprof -top` output is
  committed instead (`bench/raw/profile-get.txt`).
- Linux peer-credential path (`SO_PEERCRED`): compile-checked, not executed on
  this host; darwin `LOCAL_PEERCRED` is tested.
