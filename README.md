# Solera

Exclusive DRAM→NVMe cache: one block, one home. No duplicate copies eating your capacity.

Solera keeps each cached block in exactly one tier (DRAM or NVMe) at steady state — unlike inclusive caches that mirror every block on both tiers, wasting half their capacity. It measures when the write cost of demotion is worth the capacity gain.

## Status

Milestones S01–S14 complete (see `docs/roadmap.md`). Core components:

| Component | Package | Purpose |
|-----------|---------|---------|
| Slab arena | `internal/arena` | Off-heap DRAM blocks, generation-checked handles |
| Sharded index | `internal/index` | Pointer-free open addressing, ~48 bytes/entry |
| DRAM pool | `internal/pool` | Put/Get/Release/Delete, 0 allocs on hit |
| Device | `internal/device` | Direct-I/O NVMe abstraction + in-memory backend |
| Segment log | `internal/segment` | Append-only, CRC32C per record, ErrTorn detection |
| Mover | `internal/mover` | State machine demote/promote, invariant 1–4 |
| Policy | `internal/policy` | Heat buckets + LRU baseline + inclusive mode |
| Metrics | `internal/metrics` | `/metrics` JSON + `/debug/pprof` |
| Evaluation | `internal/eval` | Belady / LRU / heat simulation across capacities |
| Chaos | `internal/chaos` | kill -9 + slow disk, 1000 iterations, no corrupt read |

## Quickstart

### Build

```sh
go build ./cmd/solerad/
go build ./cmd/eval/
go build ./cmd/chaos/
```

### Run solerad (in-memory NVMe tier)

```sh
./solerad \
  -socket /tmp/solerad.sock \
  -block-size 65536 \
  -num-blocks 64 \
  -segment-max 262144 \
  -metrics-addr 127.0.0.1:2112
```

Hit `http://127.0.0.1:2112/metrics` for JSON metrics; `/debug/pprof` for profiles.

### Run evaluation (Belady vs LRU vs heat)

```sh
go run ./cmd/eval -seed 42 -n 10000 -out eval_results.csv
head eval_results.csv
```

```
workload,policy,capacity,hits,misses,hit_ratio,evictions,inserts,write_amp
zipf,belady,10,4515,4005,0.5299,3995,4005,1.9975
zipf,lru,10,3101,5910,0.3441,5900,5910,1.9983
zipf,heat,10,3929,4767,0.4518,4757,4767,1.9979
```

### Run chaos (kill -9 + slow disk)

```sh
go test -race ./internal/chaos/
# 1000 iterations, no corrupt read
```

### Run benchmarks

```sh
go test -bench=BenchmarkGetHit -benchmem -run=^$ ./internal/pool/
# 0 B/op, 0 allocs/op on hit
```

## Architecture

See `docs/architecture.md` for the full design. Key ideas:

- **Exclusive residency**: a block lives in DRAM or NVMe, never both (unless inclusive mode is on). Demotion copies DRAM→NVMe; promotion copies NVMe→DRAM.
- **State machine**: `FREE → FILLING → DRAM ⇄ DEMOTING → NVME`. Exactly one authoritative residency per live key. Pinned blocks never move.
- **Segment log**: append-only NVMe records with CRC32C header. Torn writes detected as `ErrTorn`; never corrupt data.
- **Direct I/O**: `F_NOCACHE` (macOS) / `O_DIRECT` (Linux) bypasses the page cache so DRAM is the only copy.
- **Zero alloc hot path**: `Get` hit and `Release` allocate zero bytes.

## Policy

- Heat buckets (8 buckets, 0 = hottest) with decay; demote from coldest bucket.
- Client hints: `local` (bucket 0), `sparse-index` (bucket 4), `cold` (bucket 7).
- LRU baseline for comparison; Belady optimal as upper bound (offline simulator in `internal/eval`).
- Inclusive mode: demotion retains the DRAM copy (duplication on NVMe).

## Testing

```sh
go test -race ./...       # all packages, race detector
go test ./internal/chaos/ # kill -9 + slow disk, 1000 iterations
go vet ./...              # static analysis
```

## Layout

```
cmd/{solerad,eval,chaos}/
internal/{arena,index,segment,device,mover,policy,proto,trace,metrics,eval,chaos}/
client/
bench/
docs/{architecture.md,roadmap.md,adr/}
```

## Trade-offs

- **Write amplification**: every demotion writes one full block to NVMe. For write-heavy workloads this can exceed the capacity benefit. The evaluation dashboard quantifies this per workload.
- **No durability**: this is a cache, not a database. A kill -9 loses all DRAM-resident blocks; NVMe-resident blocks survive (segment log persists).
- **Single-node**: no replication, no distributed consistency. Designed for one host with local NVMe.
- **Fixed block size**: all blocks are the same size; no size classes implemented yet (roadmap stretch).

## Contributing

See `AGENTS.md` for development workflow: one task per PR, `<500 lines excluding fixtures`, run `make check`, never weaken tests.
