## Workflow

1. Take one task card from Roadmap.md. Do not start a task whose dependencies are open.
2. Write the acceptance test first. It must fail for the right reason.
3. Implement the smallest change that passes. One task, one PR, under 500 lines excluding fixtures.
4. Run `make check`. Report the real output. Never claim a command passed without running it.
5. Never weaken a test, invariant, benchmark or threshold to get green. Stop and report instead.
6. A change to an interface or invariant needs an ADR in `docs/adr/` and human approval.

## `make check`

`gofmt -l`, `go vet`, `staticcheck`, `golangci-lint`, `go test -race ./...`, `govulncheck`.
Pin every tool version and the Go toolchain (latest stable at Day 1).

## Go standards

- `context.Context` first on anything that blocks. Every goroutine has an owner and a stop path (`errgroup`).
- Wrap errors with `%w`; sentinel errors for conditions callers branch on. No panics in library code.
- `log/slog`, structured. No logging on hot paths.
- Interfaces are declared by the consumer, only at real boundaries.
- Inject clock and randomness. Policy code never calls `time.Now` or global `rand`.
- Never depend on map iteration order in anything that must be reproducible.
- Bounded queues only. Every queue has a documented overflow behaviour.
- `unsafe` only with a benchmark proving the gain, a comment stating the invariant, and a fuzz test.

## Performance method

1. Correct, then measure, then optimize. A baseline benchmark lands before any optimization.
2. Compare with `benchstat`, at least 10 runs, machine idle, on AC power.
3. Zero-allocation hot paths are enforced with `testing.AllocsPerRun`.
4. Commit a PGO profile (`default.pgo`) only if benchstat shows a gain.
5. Latency is reported as p50/p99/p999 from an open-loop load generator (no coordinated omission).
6. Every number in a README is produced by a script in `bench/`, with raw output, hardware and commit.

## Human-owned (agents may propose, a human writes or reviews line by line)

The core policy or state machine of each project, concurrency primitives, recovery code.
