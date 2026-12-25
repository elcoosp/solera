# Checkpoint format and recovery

A checkpoint is an integrity-checked snapshot of the mover's live key set taken
at a known log offset. Recovery restores the live set from the checkpoint and
then applies the log records written after that offset (a write-ahead log tail),
so a crash between the checkpoint and later writes loses nothing.

## File layout

```
header (32 bytes)
  offset  size  field
  0       4     magic "SOLC"
  4       2     major version (u16) = 1
  6       2     minor version (u16) = 0
  8       8     logOffset (i64) — segment size when the snapshot was taken
  16      4     recordCount (u32)
  20      4     bodyCRC (u32) — CRC32C (Castagnoli) over the body
  24      8     reserved (zero)

body (recordCount records, contiguous)
  key       [32]byte
  length    u32       payload length (<= 4 MiB)
  flags     u32       segment record flags (0 = data)
  trace     [16]byte  lineage trace ID
  payload   [length]byte
```

## Atomic write

1. Create a temporary file in the destination directory (`os.CreateTemp`).
2. Write header + body; `fsync` the file; close it.
3. `rename(2)` the temp file over the destination (atomic on POSIX).
4. `fsync` the directory.

A crash at any point leaves either the old checkpoint or the complete new one;
a stray temp file is ignored by readers.

## Integrity and version checks

- Magic mismatch, short file, CRC mismatch, out-of-range counts/lengths or
  trailing bytes → `soleraerr.ErrCheckpointCorrupt`.
- Major version mismatch → `soleraerr.ErrSchemaIncompatible`. Minor version is
  forward compatible.
- Unknown record flags use the segment flag rules (`docs/SCHEMA_EVOLUTION.md`).

## Recovery algorithm (`mover.NewWithCheckpoint`)

1. Read and validate the checkpoint (missing file → full log replay).
2. Replay the segment log from offset 0; apply only records with
   `Offset >= checkpoint.LogOffset` on top of the checkpoint live set
   (last write wins; tombstones delete).
3. Rewrite the log with the merged live set in sorted key order so every key
   has a valid log offset; build the metadata map.

`TestCheckpointRecoveryMatchesFullReplay` asserts this yields the same live set,
bytes and trace IDs as replaying the whole log.
