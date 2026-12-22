# ADR 0002: Append-only segment log with CRC32C

## Status

Proposed

## Context

The NVMe tier needs durable, append-only storage for demoted blocks. Options considered:

1. **Overwrite-in-place**: random-access updates to fixed blocks. Requires a block device with write-atomicity guarantees; torn writes corrupt data silently.
2. **Append-only segment log**: each demotion appends a new record with key, length, and CRC32C. Old versions are garbage-collected by segment GC. Torn writes are detected by CRC mismatch on read.

## Decision

Use **append-only segment log** (`internal/segment`). Each record has a 40-byte header (32-byte key + 4-byte length + 4-byte CRC32C) followed by the payload. `Read` verifies CRC and returns `ErrTorn` on mismatch — never corrupt data.

## Consequences

- **Positive**: torn writes detected by CRC; no silent corruption.
- **Positive**: simple append-only writes suit sequential NVMe workloads.
- **Negative**: space amplification from old versions until GC runs.
- **Negative**: write amplification from GC copying live records to new segments.
- **Mitigation**: segment GC (`internal/segment/segment_gc.go`) compacts live records and reports write amplification via metrics.

## Related

- ADR 0001: exclusive cache residency
- `internal/segment/segment.go` and `segment_gc.go`
