<div align="center">
  <img src="https://cdn.jsdelivr.net/gh/elcoosp/solera@main/docs/logo.jpg" alt="Solera Logo" width="300"/>
  <p>
    <strong>An exclusive DRAM-to-NVMe cache: one block, one home, no duplicate copies eating capacity.</strong><br/>
    Solera keeps each cached block in exactly one tier (DRAM or NVMe) at steady state, unlike inclusive caches that mirror every block on both tiers and waste half their capacity. It measures when the write cost of demotion is worth the capacity gain, using heat buckets, an LRU baseline, and Belady's optimal as an offline upper bound. Blocks are pinned on Get and never move while in use.
  </p>
  <p>
    <a href="https://github.com/elcoosp/solera/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/elcoosp/solera/ci.yml?style=flat-square&label=build" alt="Build status"/></a>
    <a href="https://github.com/elcoosp/solera"><img src="https://img.shields.io/github/go.mod/go-version/elcoosp/solera?style=flat-square&label=go" alt="Go version"/></a>
    <a href="https://github.com/elcoosp/solera"><img src="https://img.shields.io/github/license/elcoosp/solera?style=flat-square" alt="License"/></a>
    <a href="https://github.com/elcoosp/solera/actions/workflows/ci.yml"><img src="https://img.shields.io/badge/tests-race-clean-green?style=flat-square" alt="Race-clean tests"/></a>
  </p>
  <p>
    <a href="#quickstart">Quickstart</a> •
    <a href="#features">Features</a> •
    <a href="#usage">Usage</a> •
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

Hit `http://127.0.0.1:2112/metrics` for JSON metrics; `/metrics/prometheus` for Prometheus text format; `/debug/pprof` for profiles.

Run evaluation (Belady vs LRU vs heat):

```sh
go run ./cmd/eval -seed 42 -n 10000 -out eval_results.csv
head -3 eval_results.csv
```

```text
workload,policy,capacity,hits,misses,hit_ratio,evictions,inserts,write_amp
zipf,belady,10,4515,4005,0.5299,3995,4005,1.9975
zipf,lru,10,3101,5910,0.3441,5900,5910,1.9983
```

Run chaos (kill -9 plus slow disk, 1000 iterations):

```sh
go test -race ./internal/chaos/
```

## Features

- **Exclusive residency**: each block lives in DRAM or NVMe, never both, so capacity is not duplicated across tiers. Inclusive mode optionally retains the DRAM copy on demote.
- **Zero-allocation hot path**: `Get` hit and `Release` allocate zero bytes on a 64 KiB block (measured with `testing.AllocsPerRun`).
- **State machine**: `FREE → FILLING → DRAM ⇄ DEMOTING → NVMe` with exactly one authoritative residency per live key. Pinned blocks never move.
- **Segment log**: append-only NVMe records with CRC32C per record; torn writes are detected as `ErrTorn` and never return corrupt data.
- **Direct I/O**: `F_NOCACHE` (macOS) or `O_DIRECT` (Linux) bypasses the page cache so DRAM is the only copy.
- **Metrics**: JSON at `/metrics`, Prometheus text format at `/metrics/prometheus`, and OpenTelemetry gauges for DRAM/NVMe usage, write amplification, fragmentation, and pinned blocks.
- **Profiling**: `/debug/pprof` exposes CPU, heap, block, and mutex profiles; `bench/profile.sh` collects all four in one command.
- **Chaos testing**: 1000-iteration kill -9 and slow-disk tests verify no read ever returns corrupt data under crash or injected failure.

## How it works

```mermaid
flowchart LR
    Client[UDS client] -->|proto frame| Server[solerad server]
    Server --> Mover[Mover state machine]
    Mover -->|promote| Pool[DRAM slab pool]
    Mover -->|demote| Segment[NVMe segment log]
    Policy[Heat-bucket policy] -.->|victim| Mover
```

The mover coordinates demotion (DRAM → NVMe) and promotion (NVMe → DRAM) between an off-heap slab arena (`internal/arena`) and an append-only CRC-checked segment log (`internal/segment`). A sharded pointer-free index (`internal/index`) maps keys to arena offsets (~48 bytes per entry). Heat buckets (`internal/policy`) pick demotion victims; an offline simulator (`internal/eval`) compares Belady's optimal, LRU, and heat across capacities.

## Usage

### Run solerad (in-memory NVMe tier)

```sh
./solerad \
  -socket /tmp/solerad.sock \
  -block-size 65536 \
  -num-blocks 64 \
  -segment-max 262144 \
  -metrics-addr 127.0.0.1:2112
```

Flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `-socket` | `/tmp/solerad.sock` | Unix domain socket path |
| `-block-size` | `65536` | DRAM block size in bytes |
| `-num-blocks` | `64` | Number of DRAM blocks |
| `-segment` | empty | Segment log file path (empty = in-memory) |
| `-segment-max` | `262144` | Segment max size in bytes |
| `-metrics-addr` | `127.0.0.1:2112` | Metrics HTTP listen address |

### Run evaluation

```sh
go run ./cmd/eval -seed 42 -n 10000 -caps "10,50,100,200,400" -out eval_results.csv
```

One command rebuilds figures (CSV + SVG charts):

```sh
sh bench/rebuild.sh 42 10000
```

### Collect profiles

```sh
sh bench/profile.sh 127.0.0.1:2112 /tmp/solera-profiles 5
```

## Status

> [!NOTE]
> Stable. All 14 packages pass `go test -race`. Benchmarks show 0 B/op and 0 allocs/op on a Get hit. CI runs fmt, vet, golangci-lint v2, race tests, and govulncheck on every push and pull request.

## Learn more

- [Roadmap](docs/roadmap.md)
- [Architecture](docs/architecture.md)
- [ADR 0001: Exclusive cache](docs/adr/0001-exclusive-cache.md)
- [ADR 0002: Segment log](docs/adr/0002-segment-log.md)
- [Development workflow](AGENTS.md)
