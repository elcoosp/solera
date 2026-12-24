# Solera — Hardening Status

Ratchet source of truth: `milestones/SO-P*.md` front matter.
Generated machine-readable copy: `docs/status.json` (`go run ./cmd/status`).
Findings ledger: `docs/AUDIT.md`.

## Phase status

| Gate | Scope | State |
|---|---|---|
| G0 | P0 verification & truth (SO-P0-01..03) | **done** |
| G1 | P1 core invariants I1/I4/I5 | pending |
| G2 | P2 device & IO truth | pending |
| G3 | P3 server & client | pending |
| G4 | P4 performance evidence (I3 proven) | pending |
| G5 | P5 chaos, soak, security | pending |
| G6 | P6 release | pending |

## P0 result (2026-12-24, commit `c6a9554` audited)

- `docs/AUDIT.md` records a verdict, file:line and repro for every hypothesis
  H01–H12. Confirmed: H01, H02, H03, H04, H07, H08, H09, H10, H11 (partial),
  H12. Killed: H05 (no `unsafe`; the off-heap claim is false), H06 (proto
  limits enforced, 4M fuzz execs clean).
- CI/Makefile theatre replaced; tools pinned; module path is now
  `github.com/elcoosp/solera`.
- goleak `TestMain` verified per package (leak probe caught); `client` gained
  its missing TestMain.

## Executable invariant gates (current state)

CI is **red by design** until the corresponding rows land; each red test is the
acceptance test for its fix row.

| Invariant | Gate | State | Fix row |
|---|---|---|---|
| I1 EXCLUSIVE | `TestExclusiveInvariant`, `TestDoublePinRelease` | RED | SO-P1-01 |
| I2 NO-LOSS | `TestAckedPutIsFsynced`, `TestAckedPutSurvivesRestart` | RED | SO-P1-02 |
| I3 ZERO-ALLOC | `TestZeroAllocGet` (mover) RED, `TestGetZeroAllocs` (pool) GREEN | RED | SO-P4-01 |
| I4 GC-SAFE | `TestGCOutputDeterministic` | RED | SO-P1-03 |
| I5 ORDER | `TestGCOutputDeterministic`, `TestEvalReproducible` | RED | SO-P1-04 |
| I6 ISOLATION | none — single-tenant by construction | doc | SO-P5-03 |

Green gates added in P0: `TestDecodeRejectsOversizedFrame`,
`TestDecodePartialFrameIsError`, `TestDecodeRejectsBadMagic`,
`TestDirectAlignPerOS`.

## Next

SO-P1-01: mover state machine concurrency (human-owned per AGENTS.md — propose
the transition design for review before writing it). The failing gate is
`go test -race -run TestExclusiveInvariant ./internal/mover/`.
