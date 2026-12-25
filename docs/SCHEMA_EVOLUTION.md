# Schema evolution

Solera has two versioned on-disk formats and one wire protocol. There is no
external schema registry (Avro/Protobuf/Confluent); the formats are versioned
in-repo and the compatibility rules below are enforced by the readers.

## Formats and versions

| Format | Version | Where |
|---|---|---|
| Segment log record | v2 (60-byte header, trace ID) | `internal/segment`, `spec/format-v2.md` |
| Checkpoint file | major 1, minor 0 | `internal/checkpoint`, `docs/CHECKPOINT_FORMAT.md` |
| Client protocol frame | v1/v2 header unchanged; ops additive | `internal/proto`, `spec/format-v2.md` |

## Compatibility rules

1. **Additive, minor-compatible changes** may reuse reserved fields or add new
   opcodes/flag bits only after this document is updated. A reader must ignore
   fields it does not know (e.g. the protocol `flags` byte, a newer checkpoint
   minor version).
2. **Flag bits.** Record flags use bit 0 for a tombstone. Bits 1..31 are
   reserved and MUST be zero in v2. A reader that sees a reserved bit set
   returns `soleraerr.ErrSchemaIncompatible` — it does not treat the record as
   torn data and does not silently drop it. A writer refuses to emit them.
3. **Major version bump** is required for any layout change (header size,
   field order, checksum coverage). A reader with a different major version
   refuses the file:
   - checkpoint major mismatch → `ErrSchemaIncompatible`;
   - segment log: v1 logs are unreadable by the v2 reader; replay stops at the
     first record (torn) and the tail is quarantined when a DLQ is configured.
4. **Deploy-time validation.** `go run ./cmd/vectors -verify` re-derives the
   golden vectors and compares them with the committed binaries, JSON and
   SHA-256 manifest, catching any accidental layout drift in CI. Checkpoint
   version constants live in `internal/checkpoint/checkpoint.go`.
5. **Incompatible changes are rejected**, never coerced: unknown major version,
   unknown flag bits, and a shorter-than-header file all fail closed.

## Guidance for adding a field

- Bump the minor version when the new field fits in reserved space and old
  readers can ignore it.
- Bump the major version when the layout changes; add a new decoder and keep
  the old one only if an explicit migration tool reads the old format offline.
- Update `spec/format-v2.md`, regenerate `spec/vectors/` (`go run ./cmd/vectors`),
  and update the golden-vector check in CI.
