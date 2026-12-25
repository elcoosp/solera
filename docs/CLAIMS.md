# Solera — Claims ledger

Every quantitative claim in the README must appear here and be backed by a row
in `bench/ledger.jsonl` (written by `bench/ledger.sh`). `go run ./cmd/claims`
fails if a claim is not ledger-backed or violates its bound.

| claim | benchmark | metric | bound |
|---|---|---|---|
| DRAM Get hit allocates nothing | BenchmarkGetHit | allocs/op | ==0 |
| DRAM Put allocates nothing | BenchmarkPut | allocs/op | ==0 |
| mover Put+Get hit allocates nothing | BenchmarkMoverPutGet | allocs/op | ==0 |
| mover Get hit allocates nothing (gate) | BenchmarkMoverPutGet | B/op | ==0 |
| Process ≥ 100K records/sec (warm DRAM Get + Release pipeline) | BenchmarkPipelineThroughput | records_per_sec | >=100000 |
| Warm DRAM Get p99 latency < 10 ms (open-loop loadgen) | Loadgen-dram-hit | p99_ns | <=10000000 |

Note: the mover benchmark's `ns/op` includes a write-ahead append with fsync, so
it is not a hit-path latency number; the hit-path latency is recorded from
`cmd/loadgen` in the same ledger file.
