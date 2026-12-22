# Solera: Roadmap (15 days)

Cards are sequential: each depends on the one before it.

| Day | ID | Deliverable | Acceptance |
|---|---|---|---|
| 1 | S01 | Repo, CI, trace generator | Deterministic by seed |
| 2 | S02 | Slab arena off-heap | No overlap under fuzzed alloc/free |
| 3 | S03 | Pointer-free sharded index (**human-reviewed**) | Model test vs `map`; bytes per entry reported |
| 4 | S04 | DRAM pool: Put/Get/Release/Delete | 0 allocs on hit; `-race` stress |
| 5 | S05 | `Device` abstraction, direct I/O, segment log | Torn record detected by CRC |
| 6-7 | S06 | State machine and mover (**human-written**) | Invariants 1-4 under fault injection |
| 8 | S07 | Segment GC | Live data intact after 10x capacity of writes |
| 9 | S08 | Heat buckets + LRU baselines + inclusive mode | Same traces, same code path |
| 10 | S09 | UDS protocol + shared memory + client | Client crash frees its pins |
| 11 | S10 | Metrics: tiers, fragmentation, write amplification | Dashboard JSON committed |
| 12 | S11 | Profiling: CPU, heap, block, mutex | Flamegraphs before/after with benchstat |
| 13 | S12 | Full evaluation incl. Belady | One command rebuilds figures |
| 14 | S13 | `kill -9` and slow-disk chaos | 1,000 iterations, no corrupt read |
| 15 | S14 | README, demo, trade-off write-up | Fresh clone reproduces |

**Gate (Day 7):** if direct I/O is unstable on macOS, run NVMe benchmarks in a Linux VM and label them.

## Definition of Done
- [ ] Figure: distinct capacity and hit ratio, exclusive vs inclusive
- [ ] Flamegraph and heap numbers showing index cost against capacity gained
- [ ] Write amplification and the losing workload published

## If late, cut
Dedup, sparsity hints, warm restart. Never cut the invariant tests or the inclusive baseline.
