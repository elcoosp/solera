# Purity contract

The engine has no user-supplied transform stage; the deterministic decision and
evaluation code is kept pure and separated from effectful I/O.

## Pure code (no side effects, deterministic)

| Component | Contract | Tests |
|---|---|---|
| `internal/policy` | `Touch`/`Pin`/`Unpin`/`Forget`/`DemoteCandidate` depend only on call history and the passed hint; no clock, no global RNG, no I/O. The same call sequence yields the same candidate sequence. | `TestPolicyDeterministic` (rapid), `policy_test.go` |
| `internal/trace` | trace generation is a pure function of the seed (`rand.NewPCG`); same seed → same events. | `trace_test.go` |
| `internal/eval` | `Sim`, `RunAll`, `RunWorkloads` are pure: no clock, no global RNG, no I/O; ties break on key bytes; workload order sorted. | `TestEvalReproducible`, `eval_test.go` |
| `internal/mover.pickVictimLocked` | victim selection is deterministic (policy candidate, then lowest key in byte order). | `TestExclusiveModel`, `TestDeterministicVictim` |

## Effectful code (isolated boundaries)

| Component | Side effect |
|---|---|
| `internal/device` | file/syscall I/O |
| `internal/segment` | append + fsync, replay |
| `internal/mover` | WAL writes, pool allocation |
| `internal/checkpoint` | temp file + fsync + rename |
| `internal/dlq` | append + fsync |
| `cmd/solerad` | sockets, signals, heap sampler |
| `internal/metrics` | HTTP metrics, OTel export |
| `internal/chaos` | injected delays/faults (seeded) |

## Rules

- Pure code never calls `time.Now`, `math/rand` globals, `os`, `net`, or
  `slog`. Timestamps and randomness are injected (`Options.Now`, seeds).
- `ErrTransformFailed` is reserved for callers that add a transform layer; any
  such transform must be pure and idempotent (exactly-once contract), and this
  contract applies to it.
- Any change to a pure component must be covered by a determinism or property
  test so I5 (reproducible ordering) stays gate-enforced.
