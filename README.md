<div align="center">
  <img src="https://cdn.jsdelivr.net/gh/elcoosp/solera@main/docs/logo.jpg" alt="Solera Logo" width="300"/>
  <p>
    <strong>An exclusive DRAM-to-NVMe block cache: each block has one authoritative home,
    and a warm DRAM hit costs zero allocations.</strong><br/>
    Solera keeps one authoritative residency per live key — DRAM or NVMe — and uses an
    append-only write-ahead segment log so an acknowledged Put survives a crash. Heat
    buckets pick demotion victims; LRU and Belady's optimal are offline baselines.
  </p>
  <p>
    <a href="https://github.com/elcoosp/solera/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/elcoosp/solera/ci.yml?style=flat-square&label=build" alt="Build status"/></a>
    <a href="https://github.com/elcoosp/solera"><img src="https://img.shields.io/github/go.mod/go-version/elcoosp/solera?style=flat-square&label=go" alt="Go version"/></a>
    <a href="https://github.com/elcoosp/solera"><img src="https://img.shields.io/github/license/elcoosp/solera?style=flat-square" alt="License"/></a>
  </p>
  <p>
    <a href="#quickstart">Quickstart</a> •
    <a href="#features">Features</a> •
    <a href="#invariants-and-gates">Invariants</a> •
    <a href="#evidence">Evidence</a> •
    <a href="docs/">Docs</a>
  </p>
</div>

## Quickstart

Requires Go 1.27+.

```sh
go build ./cmd/solerad/
go build ./cmd/eval/
```

Run solerad with an in-memory NVMe tier:

```sh
./solerad \
  -socket /tmp/solerad.sock \
  -block-size 65536 \
  -num-blocks 64 \
  -segment-max 262144 \
  -metrics-addr 127.0.0.1:2112
```

`http://127.0.0.1:2112/metrics` serves JSON metrics, `/metrics/prometheus`
serves Prometheus text, and `/debug/pprof` serves profiles. The data path is a
Unix domain socket that accepts only same-UID peers.

Run evaluation (Belady vs LRU vs heat) — deterministic for a given seed:

```sh
go run ./cmd/eval -seed 42 -n 10000 -out eval_results.csv
head -3 eval_results.csv
```

## Features

- **Single authoritative residency**: each live key is DRAM-resident or
  NVMe-resident, never both as a serving copy. Inclusive mode optionally keeps
  the DRAM copy on demote (`policy.Inclusive(true)`).
- **Write-ahead log**: every `Put` appends a CRC32C-framed record to the segment
  log and fsyncs before acknowledging. `Delete` writes a tombstone. Recovery
  replays the log, stops at a torn tail, and truncates it.
- **Zero-allocation hit path**: `pool.Get` and `mover.Get` on a DRAM hit (with
  `Release`) perform 0 allocations, enforced by `testing.AllocsPerRun` gates in
  CI. Promoting from NVMe reads the log record and is not zero-alloc.
- **Torn-write detection**: a corrupt record's CRC fails and `Read` returns
  `ErrTorn`; replay truncates the log at the last valid record.
- **Direct I/O**: `F_NOCACHE` on macOS, `O_DIRECT` on Linux, with alignment
  probed from the file's block size and an aligned bounce buffer for unaligned
  I/O. Unsupported platforms fail loudly instead of falling back.
- **Typed I/O errors**: `ErrNoSpace`, `ErrIO`, `ErrShortWrite`,
  `ErrDirectUnsupported` wrap the OS error so `errors.Is` works.
- **Server hardening**: per-connection read/write deadlines, bounded connection
  count, opt-in per-connection rate limiting (`-conn-rate`, `-conn-burst`),
  peer-credential authorization, graceful drain on shutdown, separate loopback
  metrics listener.
- **Deterministic tools**: trace generation, eval CSV, GC compaction and log
  replay are seed/log ordered — no map-iteration dependence.
- **Chaos and soak**: 200-point crash matrix, 500-seed fault-injection suite,
  1000-iteration kill -9 and slow-disk runs, `cmd/soak` with goroutine/FD/heap
  ratchets.

## How it works

```mermaid
flowchart LR
    Client[UDS client] -->|proto frame| Server[solerad server]
    Server --> Mover[Mover state machine]
    Mover -->|promote / demote| Pool[DRAM slab pool]
    Mover -->|write-ahead append| Segment[NVMe segment log]
    Policy[Heat-bucket policy] -.->|victim| Mover
```

The mover coordinates demotion (DRAM → NVMe) and promotion (NVMe → DRAM)
between a slab arena (`internal/arena`), a pointer-free sharded index
(`internal/index`) and an append-only CRC32C segment log (`internal/segment`).
The DRAM block is a cache of the log record: demotion drops the DRAM copy
without re-reading or re-writing the block. Heat buckets (`internal/policy`)
pick demotion victims; an offline simulator (`internal/eval`) compares Belady's
optimal, LRU and heat across capacities.

## Usage

| Flag | Default | Meaning |
|------|---------|---------|
| `-socket` | `/tmp/solerad.sock` | Unix domain socket path |
| `-block-size` | `65536` | DRAM block size in bytes |
| `-num-blocks` | `64` | Number of DRAM blocks |
| `-segment` | empty | Segment log file path (empty = in-memory) |
| `-segment-max` | `262144` | Segment max size in bytes |
| `-metrics-addr` | `127.0.0.1:2112` | Metrics HTTP listen address (separate listener) |

## Invariants and gates

| Invariant | Gate |
|---|---|
| I1 — each key has exactly one authoritative tier; no duplicate DRAM copies | `TestExclusiveInvariant`, `TestExclusiveModel`, `TestDoublePinRelease` |
| I2 — an acknowledged Put survives a crash; tombstones are durable | `TestAckedPutIsFsynced`, `TestAckedPutSurvivesRestart`, `TestCrashMatrix` (200 crash points) |
| I3 — warm DRAM Get hit is zero-allocation | `TestZeroAllocGet`, `TestGetZeroAllocs` |
| I4 — GC never drops a reachable block or corrupts a concurrent read | `TestGCOutputDeterministic`, `TestGCInterleavedWithReadsAndAppends` |
| I5 — replay and compaction are deterministic | `TestRebuildDeterministic`, `TestGCOutputDeterministic`, `TestEvalReproducible` |
| I6 — single-tenant by construction | documented in `docs/SECURITY.md` |

`make check` runs `gofmt -l`, `go vet`, `staticcheck`, `golangci-lint`,
`go test -race`, the named invariant gates and `govulncheck`.

## Evidence

Benchmark numbers are recorded with commit, toolchain and hardware in
`bench/ledger.jsonl` by `bench/ledger.sh`; every quantitative claim in this
README is listed in `docs/CLAIMS.md` and validated by `go run ./cmd/claims`.

Measured on Apple M4 (darwin arm64), in-memory device:

- `BenchmarkGetHit`: 0 B/op, 0 allocs/op.
- `BenchmarkPut`: 0 B/op, 0 allocs/op.
- `BenchmarkMoverPutGet`: 0 B/op, 0 allocs/op (the benchmark includes the
  write-ahead fsync, so its ns/op is not a hit-path latency).
- Open-loop loadgen (p50 / p99): DRAM hit 117 µs / 4.8 ms; NVMe promote
  250 µs / 3.8 ms; miss 118 µs / 3.8 ms — see `bench/raw/loadgen.txt` for the
  macOS timer-granularity caveat.

`cmd/eval` figures: `sh bench/rebuild.sh 42 10000`.
`cmd/loadgen`: `go run ./cmd/loadgen -mode dram -n 2000 -rate 2000`.

## Format and security

- Wire and segment-log format v1: `spec/format-v1.md`, with SHA-256 golden
  vectors under `spec/vectors/` checked by `go run ./cmd/vectors -verify`.
- Security model and checklist: `docs/SECURITY.md`.
- Verification ledger from the hardening audit: `docs/AUDIT.md`.
- Status and the task ratchet: `docs/STATUS.md`, `milestones/`.

## Known limits (v0.1)

- Single-tenant, single node; no replication.
- When a Put finds the segment log full, the mover compacts it (live keys
  rewritten in sorted order, stale records and tombstones dropped) and retries;
  a single record larger than the whole segment still returns `ErrFull`.
- Compaction is atomic under the mover lock but not crash-atomic: a crash in the
  middle of a rewrite leaves a torn log that replay truncates to the new prefix.
- Rate limiting is opt-in (`-conn-rate 0` by default = unlimited).
- The arena is a Go-heap slab, not mmap.

## License

MIT — see [LICENSE](LICENSE).
