# Solera: Architecture

> One block, one home. No duplicate copies eating your capacity.

## 1. Problem
An inclusive cache keeps a block in DRAM **and** on NVMe, so the duplicated bytes add no capacity. Solera keeps each block in exactly one tier at steady state, and pays for it with a write on every demotion. The project measures when that trade is worth it.

Inspired by the zero-redundancy idea of XPool (arXiv:2612.05921), which pools GPU and host memory. Solera is a CPU-only DRAM + NVMe adaptation driven by synthetic and recorded traces. It runs no model.

## 2. Non-goals
GPU, attention kernels, durability (this is a cache), replication, object tier (stretch only).

## 3. Components
```
 client ── UDS: binary protocol + shared-memory arena ──▶ solerad
                                                         ├─ index (sharded, pointer-free)
 ops ── HTTP: /metrics, /debug/pprof ────────────────────├─ DRAM slab arena (Go slice, no pointers)
                                                         ├─ NVMe segment log
                                                         └─ mover (demote / promote)
```
Native macOS and Linux. Direct I/O: `F_NOCACHE` on macOS, `O_DIRECT` on Linux, behind one `Device` interface. Without it, the page cache silently creates the redundancy the project removes.

## 4. API
```go
type Key [32]byte

type Handle struct {
	Offset     uint64 // into the shared arena
	Length     uint32
	Generation uint32
}

type Pool interface {
	Put(ctx context.Context, k Key, data []byte) error
	// Get pins the block in DRAM until Release or client disconnect.
	Get(ctx context.Context, k Key) (Handle, error)
	Release(h Handle) error
	Delete(ctx context.Context, k Key) error
}

var (
	ErrNotFound  = errors.New("solera: not found")
	ErrExhausted = errors.New("solera: all blocks pinned")
)
```
Values are immutable: `Put` of an existing key with different bytes is an error.
Pins are released on explicit `Release` or socket close, **never by timeout**: reclaiming memory a client is still reading corrupts data. A per-client pin quota limits abuse.

## 5. Block state machine
```
FREE → FILLING → DRAM ⇄ DEMOTING → NVME
                  ▲                  │
                  └──── PROMOTING ◀──┘
```
- Exactly one **authoritative** residency at any instant. During a move two physical copies exist; the index flips atomically, then the source is reclaimed.
- A `Get` during `DEMOTING` cancels the demotion. Concurrent `Get`s of an NVMe block share one promotion.
- A failed write keeps the block in DRAM. A checksum failure returns `ErrNotFound` and increments a counter.
- A small reserve of free DRAM blocks is kept for promotions, so movement cannot deadlock.

## 6. Data structures
- Size classes (for example 16, 64, 256 KiB); slab allocator per class, per-shard free lists.
- Index: open addressing in flat slices with no pointers, so the GC does not scan it. Budget ≤ 64 bytes per block.
- NVMe: append-only segments, per-record header (key, length, CRC32C), footer index. Segment GC copies live records; report write amplification.
- Restart: start empty (v1). Warm restart from footers is a stretch.

## 7. Policy
- Pinned blocks and the active window are never demoted.
- Heat buckets with decay; demote from the coldest bucket. O(1) updates.
- Sparsity-aware hint: clients tag blocks `local`, `sparse-index` or `cold`, which sets the initial bucket.
- Optional dedup of identical values through an indirection with reference counts. Off by default; measured separately.
- Baselines: inclusive LRU, exclusive LRU, and Belady on recorded traces as an upper bound.

## 8. Performance design
- Zero allocations for `Get` hit and `Release`.
- Sharded locks chosen by key hash; no global lock on the hit path. Measure before going lock-free.
- Batched, aligned NVMe writes; bounded in-flight I/O; backpressure to `Put`.
- Targets (to measure): p99 DRAM hit round trip < 50 µs over UDS; index overhead < 0.1% at 64 KiB blocks; GC pause p99 < 1 ms under load.

## 9. Invariants and testing
1. Bytes returned equal bytes put (checksummed end to end).
2. One authoritative residency per live key.
3. A pinned block never moves or gets reused.
4. DRAM + NVMe usage never exceeds quota.

Model-based test against an in-memory map; `-race` stress; fault-injecting `Device` (errors, torn writes, slow I/O); fuzz the wire protocol; `kill -9` loop.

## 10. Evaluation
Traces: Zipf, sliding window with sparse far lookups, multi-session agent with long idle periods (context: arXiv:2612.29155).
Report distinct capacity, hit ratio by tier, p99 latency, NVMe bytes written per request, index memory, GC. Show the workload where inclusive caching wins.

## 11. Layout
```
cmd/{solerad,solera-bench}
internal/{arena,index,segment,device,mover,policy,proto,trace}
client/  bench/  docs/adr/
```
