# Solera — P0 Verification Ledger (SO-P0-01)

Date: 2026-12-24
Commit audited: c6a9554 (`main`)
Hardware/toolchain: Apple M4 (macOS arm64), go1.27.5 (same as `go.mod` `toolchain`).
Every verdict below was produced by a command that was actually run; the command
and its observed output are quoted. No source finding was taken on trust.

## Verdict summary

| H | Hypothesis | Verdict | Severity | Red gate |
|---|---|---|---|---|
| H01 | Exclusive invariant breaks under concurrent promote/demote/evict | **CONFIRMED** | high | `TestExclusiveInvariant`, `TestDoublePinRelease` |
| H02 | Zero-alloc Get hit is unproven/false | **CONFIRMED** (mover path: 1 alloc/op) | high | `TestZeroAllocGet` |
| H03 | Segment log crash consistency missing | **CONFIRMED** | high | `TestAckedPutIsFsynced`, `TestAckedPutSurvivesRestart` |
| H04 | O_DIRECT alignment broken; stub silent | **CONFIRMED** | high | `TestDirectSegmentFramingIsAligned` |
| H05 | arena uses unsafe with lifetime hazards | **KILLED** (no `unsafe`; off-heap claim false) | low | — |
| H06 | Proto framing accepts oversized/partial frames | **KILLED** (limits enforced; fuzz clean) | info | `TestDecodeRejectsOversizedFrame` et al. (green) |
| H07 | client/solerad leaks, no timeouts/authn/drain | **CONFIRMED** | high | `TestGetTimeoutDoesNotLeakReader` |
| H08 | GC deletes live segments / non-deterministic / leaks | **PARTIAL** (no use-after-free; non-deterministic, leaks devices, no crash safety) | medium | `TestGCOutputDeterministic` |
| H09 | eval/sim not deterministic | **CONFIRMED** | medium | `TestEvalReproducible` |
| H10 | CI is theatre / toolchain mismatch | **CONFIRMED** | medium | fixed in SO-P0-02 |
| H11 | Hot-path trace overhead / metrics cardinality | **PARTIAL** (1 alloc/Get from tracer; cardinality bounded) | low | covered by H02 gate |
| H12 | No format spec / golden vectors | **CONFIRMED** | info | SO-P6-01 |

Baseline before P0: `go build ./... && go vet ./...` OK; `go test -race -count=1 ./...`
green in all 12 test packages. All findings below are behavioural, not
compile-breaking.

---

## H01 — Exclusive invariant under concurrency — CONFIRMED

**Locations:** `internal/mover/mover.go:339-354` (DemoteOne), `:254-278` (Release),
`:213-231` (Put NVMe), `:143` (Get NVMe), `:328` (victim fallback).

**Finding 1 (data race / corrupted demotion, high).** `DemoteOne` reads the
arena data slice under `m.mu`, then *releases the lock* (mover.go:349) and calls
`m.seg.Append(key, data)` (mover.go:351), which reads that arena memory. A
concurrent `Get`/`Put` can allocate the same block (`arena.zeroBytes`,
`internal/arena/arena.go:181`) or `Delete` can free it and `Put` can repopulate
it, so the bytes written to NVMe are torn/modified and the race detector flags
an unsynchronised write/read on the arena block.

Repro:

```
go test -race -count=1 -run TestExclusiveInvariant ./internal/mover/
```

Observed:

```
WARNING: DATA RACE
Write at ... by goroutine 21:
  solera/internal/arena.zeroBytes()  internal/arena/arena.go:210
  solera/internal/arena.(*shard).alloc()  internal/arena/arena.go:181
  ...
  solera/internal/mover.(*Mover).Get()  internal/mover/mover.go:124
Previous read at ... by goroutine 20:
  runtime.slicecopy()
  solera/internal/device.(*MemDevice).WriteAt()  internal/device/device.go:193
  solera/internal/segment.(*Segment).Append()  internal/segment/segment.go:78
  solera/internal/mover.(*Mover).DemoteOne()  internal/mover/mover.go:351
```

**Finding 2 (pin refcount bug, deterministic).** `Release` (mover.go:275)
deletes the `dramTo` entry on the first release regardless of remaining pins. A
block pinned twice (two `Get`s) fails its second `Release`.

```
go test -count=1 -run TestDoublePinRelease ./internal/mover/
--- FAIL: TestDoublePinRelease
    second release of twice-pinned block: solera: invalid handle
```

**Finding 3 (lost write, medium).** `Put` on an NVMe-resident key drops `m.mu`
between `seg.Append` and the re-check (mover.go:213-231). If a concurrent `Get`
promotes the key in that window, `Put` returns `ErrNotFound` although the append
succeeded (the write is not applied). Symmetrically, `Get` on the NVMe path
returns a spurious `ErrNotFound` if a concurrent `Get` promoted first
(mover.go:143).

**Finding 4 (map-order dependence, low).** `DemoteOne`'s fallback scans `m.meta`
(mover.go:328) and takes the first eligible block — victim selection is
map-iteration dependent, which AGENTS.md forbids for anything reproducible.

**Finding 5 (orphan records).** A demotion that loses the re-check race returns
`nil` after having appended a valid record (mover.go:359-361). The logical tier
stays single-valued, but the append-only log accumulates unreferenced copies;
any future log-replay rebuild must resolve duplicates by last-write-wins.

**What still holds.** The tier label is a single enum mutated only under `m.mu`,
so the *logical* "exactly one tier" count is structurally 1. The *physical*
guarantee (an arena block is immutable while demote reads it) is what breaks.

## H02 — Zero-allocation Get hits — CONFIRMED (mover path)

Measured with `testing.AllocsPerRun(1000, ...)` and `-benchmem`:

| Path | allocs/op |
|---|---|
| `pool.Get` hit + `Release` | **0** |
| `mover.Get` DRAM hit + `Release` (no policy) | **1** |
| `mover.Get` DRAM hit + `Release` (with policy) | **1** |
| `otelTracer.Start` + `End` (noop tracer) | **1** |

```
go test -count=1 -run TestZeroAllocGet ./internal/mover/
--- FAIL: TestZeroAllocGet
    mover.Get DRAM hit allocates 1 allocs/op, want 0
```

```
go test -run='^$' -bench='BenchmarkGetHit|BenchmarkPut' -benchmem ./internal/pool/
BenchmarkGetHit-10   1782021   245.6 ns/op   0 B/op   0 allocs/op
BenchmarkPut-10       101283  6733 ns/op     0 B/op   0 allocs/op
go test -run='^$' -bench=BenchmarkMover -benchmem ./internal/mover/
BenchmarkMoverPutGet-10        4617  38448 ns/op   96 B/op   2 allocs/op
BenchmarkMoverDemotePromote-10 425240 331.5 ns/op 137 B/op   3 allocs/op
```

Cause: `mover.Get` calls `otelTracer.Start` unconditionally (mover.go:98); the
OpenTelemetry noop tracer still allocates one span per call. The README claim
("`Get` hit and `Release` allocate zero bytes ... measured with
`testing.AllocsPerRun`") is true for `pool.Get` and false for the mover hit
path. Existing gate `internal/pool/pool_test.go:97 TestGetZeroAllocs` covers the
pool only.

## H03 — Segment crash consistency — CONFIRMED (absent)

**No fsync-before-ack.** `Segment.Append` (segment.go:60-83) writes the 40-byte
header and the payload with two `WriteAt` calls and never calls `dev.Sync()`.

```
go test -count=1 -run TestAckedPutIsFsynced ./internal/mover/
--- FAIL: TestAckedPutIsFsynced
    acknowledged Put performed 0 fsyncs on the segment device
```

**No recovery / index rebuild.** `mover.New` starts with an empty `meta` map and
`segment.Open` only sets `size = dev.Size()`; no part of the code scans the log.
A fresh mover over the same segment device cannot read any acknowledged key:

```
go test -count=1 -run TestAckedPutSurvivesRestart ./internal/mover/
--- FAIL: TestAckedPutSurvivesRestart
    after restart, acknowledged key is unreadable: solera: not found
```

**Torn tail.** CRC32 over key+length+data detects corruption (`ErrTorn`,
`internal/segment/segment.go:104-107`, covered by the existing
`TestTornRecordDetected`), but `Open` does not scan/truncate a torn tail, so the
next append lands after the torn record and replay is not defined (I5 unmet).
The two-write framing leaves a window in which a crash produces a valid-looking
header with a missing payload.

**Chaos coverage is weaker than it reads.** `internal/chaos/chaos_test.go:60-68`
re-`Put`s every key into the new mover after the simulated crash, so the test
never asserts that the log recovers state ("Key may have been lost in a crash;
not a corruption"). Also `internal/chaos/chaos.go:154` panics inside library
code (AGENTS.md: no panics in library code).

## H04 — O_DIRECT correctness — CONFIRMED

- Darwin: `internal/device/device_direct_darwin.go:18` sets `F_NOCACHE` — the
  hypothesis's "darwin uses F_NOCACHE" is implemented. `Sync()` calls
  `file.Sync()`, not `F_FULLFSYNC`; no durability claim is therefore met even
  once fsync is added.
- Linux: `internal/device/device_direct_linux.go:13` uses `O_DIRECT` with a
  hard-coded 512 alignment (`defaultAlign`), no probing of the logical block
  size. Not exercised here (macOS host); the Linux path is compile-reviewed only.
- Alignment vs framing: `OSDevice.WriteAt`/`ReadAt` reject any offset/length
  that is not a multiple of `Align()` (device.go:68-70, 85-87). The segment
  writes a 40-byte header and arbitrary payload lengths, so the direct path
  rejects every record:

```
go test -count=1 -run TestDirectSegmentFramingIsAligned ./internal/device/
--- FAIL: TestDirectSegmentFramingIsAligned
    segment header write rejected by direct device (align=4096): solera: unaligned direct I/O
```

  `solerad -segment <path>` opens the device with `direct = true`
  (cmd/solerad/main.go:214), so the file-backed path fails at its first write.
- Stub: `internal/device/device_direct_stub.go:11-14` silently falls back to
  buffered I/O with no build-time or runtime signal.

## H05 — arena unsafe — KILLED

`rg unsafe` finds exactly one hit, `internal/index/index_test.go:71` (a
`unsafe.Sizeof` assertion on `entry`). `internal/arena` uses no `unsafe`, no
`syscall`, no `mmap`: the backing store is a plain Go slice
(`arena.go:65 data: make([]byte, total)`), so the README/architecture claims of
an "off-heap slab arena" are false (documentation drift, not a lifetime hazard).

Lifetime handling that does exist: per-block generation checks in
`shard.free` (`arena.go:194`) reject double free; `Arena.Slice` (`arena.go:91`)
does not validate the generation, so a stale handle silently reads a reallocated
block — the mover guards with its own `gen`, the pool guards with pins. The
race in H01 is a mover-level lifetime bug, not an unsafe-code bug.

## H06 — proto framing — KILLED (with notes)

- `Decode` checks `datalen > MaxData` before allocating (`proto.go:130-132`).
- New gates (green): `TestDecodeRejectsOversizedFrame`,
  `TestDecodePartialFrameIsError`, `TestDecodeRejectsBadMagic` in
  `internal/proto/limits_test.go`.
- Fuzz: `go test -fuzz=FuzzDecode -fuzztime=15s ./internal/proto/` →
  `execs: 4081813, new interesting: 0 (total: 13)`, PASS.
- Remaining gaps: `Frame.Encode` has no MaxData guard (`proto.go:78`); unknown
  opcodes are accepted by `Decode`; frame flags are ignored; no read/write
  deadline on the server connection (see H07).

## H07 — client/conn + solerad — CONFIRMED

**Goroutine leak + no deadline.** `client/conn.go:213-233` spawns a reader
goroutine per request; on `ctx.Done()` it returns `errTimeout` without closing
or unblocking the socket, so the goroutine stays blocked in `proto.Decode`
forever and the connection stream is left desynchronised for the next caller.

```
go test -count=1 -run TestGetTimeoutDoesNotLeakReader ./client/
--- FAIL: TestGetTimeoutDoesNotLeakReader
    goroutine leaked after timed-out Get: before=2 after=3
```

Further client defects (read, not separately run): `Release` passes
`context.Background()` (conn.go:150) so it can block forever; no write mutex,
so concurrent `Put`/`Get` interleave frames on one conn; no deadlines on the
`net.Conn`.

**Server (`cmd/solerad/main.go`).** No `SetReadDeadline`/`SetWriteDeadline`
anywhere; one unbounded goroutine per connection (`Serve`); the `handle` loop
never checks `ctx.Done()` so it is not drained on shutdown and `main` exits
without waiting for handlers; pins are released only when the client closes;
UDS is `chmod 0600` but there is no `SO_PEERCRED` check and no mTLS; a stale
socket file is not removed before `net.Listen` (restart fails with
"address already in use"); `proto.MaxData` is enforced on read (1 MiB) with no
bounded queue/backpressure beyond blocking writes.

## H08 — segment GC — PARTIAL

`Collector.GC` (segment_gc.go:132-177) holds `c.mu` for the whole compaction and
`Read` holds `c.mu` across `seg.Read`, so concurrent readers never observe a
half-swapped segment list and no live block is dropped (I4's in-process
"reachability" holds). What is broken:

- **Non-deterministic layout.** `for key, r := range c.live` (segment_gc.go:144)
  compacts in map order: 9 of 9 repeat runs produced a different record order.

```
go test -count=1 -run TestGCOutputDeterministic ./internal/segment/
--- FAIL: TestGCOutputDeterministic
    GC layout differs between identical runs (run 2)
```

- **Device/FD leak.** Old segments are dropped from `c.segs` without `Close`
  (segment_gc.go:169); `Segment` has no `Close` method at all.
- **No crash safety / grace epoch.** The swap is in-memory only; a crash
  mid-compaction loses the live set because there is no log replay (H03).
- **Not wired to the live path.** The mover uses `segment.Segment` directly, so
  GC never runs against mover data.

## H09 — eval/sim determinism — CONFIRMED

- `RunWorkloads` ranges over the `workloads` map (eval.go:22), so CSV row order
  varies run to run.
- `belady.evictBeladyAt` (sim.go:167-181) scans `b.inCache` (a map) and keeps
  the first victim with maximal next-use, so ties break by map order: with the
  same seed and capacity, eviction counts *differ numerically* between runs.

```
for i in 1 2 3; do go run ./cmd/eval -seed 42 -n 2000 -out /tmp/eval$i.csv; done
md5: 5b7137c4…, d42c03d9…, b263f8ec…   (all different)
multisess,belady,10,920,783,0.5402,689,783,1.8799   (run 1)
multisess,belady,10,920,783,0.5402,723,783,1.9234   (run 2)
```

`go test -count=1 -run TestEvalReproducible ./internal/eval/` fails on run 2.
No wall-clock in eval/sim (`time.Now` appears only in the metrics scrape
timestamp and a solerad test poll); no `rand.Seed`; trace generation is seeded ✓.

## H10 — CI / Makefile / module path — CONFIRMED

| Item | Current | Problem |
|---|---|---|
| `ci.yml` fmt step | `go fmt ./...` | mutates files, never fails |
| `ci.yml` lint | `golangci-lint-action@v7`, `version: latest` | unpinned |
| `ci.yml` vuln | `continue-on-error: true` | can never fail CI |
| `ci.yml` tests | `-count=1` | prompt §5 wants `-count=2`; no invariant gates |
| `ci.yml` fuzz | none | no nightly fuzz job |
| `Makefile` check | claims staticcheck | staticcheck is never invoked |
| `Makefile` fmt | `go fmt ./...` | no `gofmt -l` gate |
| `Makefile` tools | `@latest` for golangci-lint and govulncheck | unpinned |
| `go.mod` | `module solera` | module path is not `github.com/elcoosp/solera` |
| `go.mod` toolchain | `go 1.27`, `toolchain go1.27.5` | matches the host toolchain ✓ |

Fixed in SO-P0-02: `.github/workflows/ci.yml`, `Makefile`, module path.

## H11 — metrics cardinality / hot-path trace — PARTIAL

- No logging (`slog`) on the Get path (`mover`, `pool`, `arena`, `segment`,
  `index` contain none) ✓.
- Trace overhead confirmed: `otelTracer.Start` on every `mover.Get`
  (mover.go:98) costs 1 alloc/op even with the noop tracer (see H02). The
  global `otelTracer` is written by `SetTracerProvider` (mover.go:28) with no
  synchronisation — safe only if called once before use.
- Metrics cardinality bounded: 8 fixed gauges, no per-key labels
  (`internal/metrics/metrics.go:17-89`); `time.Now` only in the scrape
  timestamp. Package-level instruments are reset by `SetMeterProvider` without
  a lock (minor).

## H12 — spec / golden vectors — CONFIRMED (absent)

No `spec/` directory. The wire format is documented only in `proto.go:3-10` and
the segment record layout only in `segment.go`. No binary fixtures, no
checksums, no replay tool. Scheduled as SO-P6-01.

---

## Invariant status after P0

| Invariant | Executable gate | Status |
|---|---|---|
| I1 EXCLUSIVE | `TestExclusiveInvariant` (-race) | **RED** — H01 |
| I2 NO-LOSS | `TestAckedPutIsFsynced`, `TestAckedPutSurvivesRestart` | **RED** — H03 |
| I3 ZERO-ALLOC | `TestZeroAllocGet` (mover), `TestGetZeroAllocs` (pool) | **RED** on mover, GREEN on pool — H02 |
| I4 GC-SAFE | `TestGCOutputDeterministic` + GC/read interleave (P1-03) | **RED** on determinism; in-process reachability holds — H08 |
| I5 ORDER | `TestGCOutputDeterministic`, `TestEvalReproducible` | **RED** — H08/H09 |
| I6 ISOLATION | none | single-tenant by construction (one UDS, one namespace); document in SECURITY (SO-P5-03) |

Red gates are deliberately committed failing per SO-P0-01 acceptance; they turn
green in P1/P2/P4. `go test ./...` is expected to fail until then.

## Repro index

```
go build ./... && go vet ./...
go test -race -count=1 ./...                                   # baseline green at c6a9554
go test -race -count=1 -run TestExclusiveInvariant ./internal/mover/
go test -count=1 -run 'TestAckedPutIsFsynced|TestAckedPutSurvivesRestart|TestDoublePinRelease|TestZeroAllocGet' ./internal/mover/
go test -count=1 -run TestDirect ./internal/device/
go test -count=1 -run TestGCOutputDeterministic ./internal/segment/
go test -count=1 -run TestEvalReproducible ./internal/eval/
go test -count=1 -run TestGetTimeoutDoesNotLeakReader ./client/
go test -count=1 -run TestDecode ./internal/proto/
go test -fuzz=FuzzDecode -fuzztime=15s ./internal/proto/
go test -run='^$' -bench=GetHit -benchmem ./internal/pool/
```
