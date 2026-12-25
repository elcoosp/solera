# Solera wire and log format — v2

All multi-byte integers are little-endian. SHA-256 checksums of the golden
vectors are in `spec/vectors/MANIFEST.sha256`; `go run ./cmd/vectors -verify`
regenerates and checks every vector and runs the replay tool over the binary
fixtures.

Version history: v1 (44-byte record header, no trace ID) is superseded by v2.
A v1 reader cannot read v2 records (the header length differs); a v2 reader
rejects v1 logs as torn at the first record. Version negotiation and
compatibility rules are in `docs/SCHEMA_EVOLUTION.md`.

## 1. Client protocol frame (`internal/proto`)

```
offset  size  field
0       2     magic = 0x534F ("SO")
2       1     op
3       1     flags (0 in v2; ignored on decode)
4       4     seq (uint32)
8       4     datalen (uint32)
12      32    key
44      N     data (datalen bytes, N = datalen)
```

- `datalen` must be ≤ `MaxData = 1 << 20`. Larger values are rejected before any
  allocation.
- Ops: `1=PUT`, `2=GET`, `3=DEL`, `4=REL`, `0x80=OK`, `0x81=ERR`, `0x82=DATA`,
  `0x83=NOTFOUND`, `0x84=BACKPRESSURE`. Any other value is a bad frame.
- `DATA` responses carry a 16-byte handle `{offset u64, length u32,
  generation u32}` followed by the block bytes.
- `REL` requests carry the 16-byte handle in `data`.
- `BACKPRESSURE` means the request was refused at a bounded limit and may be
  retried; no record was dropped (`docs/BACKPRESSURE.md`).

## 2. Segment log record (`internal/segment`) — v2

Records are appended contiguously from offset 0.

```
offset  size  field
0       32    key
32      4     length (uint32, payload bytes)
36      4     crc (uint32)
40      4     flags (uint32: 0 = data, bit0 = delete tombstone; other bits reserved)
44      16    traceID (lineage identifier carried end to end)
60      N     payload (length bytes; empty for a tombstone)
```

- `crc` is CRC32C (Castagnoli) over `key || length || flags || traceID || payload`.
- `length` must be ≤ `maxRecord = 1 << 22`.
- A flag bit outside bit0 is a schema violation and is rejected with
  `ErrSchemaIncompatible` on both write and read (it is not a torn record).
- Every append is fsynced before it is acknowledged.
- Replay starts at offset 0 and stops at the first record whose CRC fails, whose
  length is invalid, or that cannot be read. The log is truncated at that
  boundary. For a given key the last valid record wins; a tombstone deletes it.

## 3. Checkpoint file (`internal/checkpoint`)

See `docs/CHECKPOINT_FORMAT.md` for the binary layout and integrity rules.

## 4. Golden vectors

| file | content |
|---|---|
| `spec/vectors/segment-basic.bin` | one segment log: data(0xaa, traced), data(0xbb), tombstone(0xaa) |
| `spec/vectors/segment-basic.json` | decoded records (offset, size, flags, trace, key, data) |
| `spec/vectors/proto-frames.bin` | PUT, GET, DEL, REL, OK, ERR, DATA, NOTFOUND frames |
| `spec/vectors/proto-frames.json` | decoded frames (op, seq, key, data) |
| `spec/vectors/MANIFEST.sha256` | SHA-256 of each `.bin` |
