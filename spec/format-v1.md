# Solera wire and log format — v1

All multi-byte integers are little-endian. SHA-256 checksums of the golden
vectors are in `spec/vectors/MANIFEST.sha256`; `go run ./cmd/vectors -verify`
regenerates and checks every vector and runs the replay tool over the binary
fixtures.

## 1. Client protocol frame (`internal/proto`)

```
offset  size  field
0       2     magic = 0x534F ("SO")
2       1     op
3       1     flags (0 in v1; ignored on decode)
4       4     seq (uint32)
8       4     datalen (uint32)
12      32    key
44      N     data (datalen bytes, N = datalen)
```

- `datalen` must be ≤ `MaxData = 1 << 20`. Larger values are rejected before any
  allocation.
- Ops: `1=PUT`, `2=GET`, `3=DEL`, `4=REL`, `0x80=OK`, `0x81=ERR`, `0x82=DATA`,
  `0x83=NOTFOUND`. Any other value is a bad frame.
- `DATA` responses carry a 16-byte handle `{offset u64, length u32,
  generation u32}` followed by the block bytes.
- `REL` requests carry the 16-byte handle in `data`.

## 2. Segment log record (`internal/segment`)

Records are appended contiguously from offset 0.

```
offset  size  field
0       32    key
32      4     length (uint32, payload bytes)
36      4     crc (uint32)
40      4     flags (uint32: 0 = data, 1 = delete tombstone)
44      N     payload (length bytes; empty for a tombstone)
```

- `crc` is CRC32C (Castagnoli) over `key || length || flags || payload`.
- `length` must be ≤ `maxRecord = 1 << 22`.
- Every append is fsynced before it is acknowledged.
- Replay starts at offset 0 and stops at the first record whose CRC fails, whose
  length/flags are invalid, or that cannot be read. The log is truncated at that
  boundary. For a given key the last valid record wins; a tombstone deletes it.

## 3. Golden vectors

| file | content |
|---|---|
| `spec/vectors/segment-basic.bin` | one segment log: data(0xaa), data(0xbb), tombstone(0xaa) |
| `spec/vectors/segment-basic.json` | decoded records (offset, size, flags, key, data) |
| `spec/vectors/proto-frames.bin` | PUT, GET, DEL, REL, OK, ERR, DATA, NOTFOUND frames |
| `spec/vectors/proto-frames.json` | decoded frames (op, seq, key, data) |
| `spec/vectors/MANIFEST.sha256` | SHA-256 of each `.bin` |
