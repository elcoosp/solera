# Error taxonomy and handling

Every failure in the engine maps onto a typed sentinel in `internal/soleraerr`
(or an existing typed package sentinel) and is wrapped with `%w`. The wire
protocol reports the class; the server counts what it can and logs at `error`.

| Error | Package | Meaning | Wire / handling | Retryable |
|---|---|---|---|---|
| `ErrBackpressure` | `soleraerr` | DRAM pool or segment quota exhausted (after one compaction attempt) | `OpBackpressure` (0x84); `backpressure_events` counter | yes, with backoff |
| `ErrResourceExhausted` | `soleraerr` | configured memory limit reached (90% sampler trip) | `OpErr`; sampler logs `slog.Error` | after operators relieve memory |
| `ErrDLQFull` | `soleraerr` | dead-letter queue byte quota reached | GC/compaction aborts; `dlq_records` gauge | after draining DLQ |
| `ErrCheckpointCorrupt` | `soleraerr` | checkpoint magic/CRC/length failure | startup fails; previous checkpoint remains | no (operator) |
| `ErrSchemaIncompatible` | `soleraerr` | unknown format version or reserved flag bit | startup/decode fails closed | no (operator) |
| `ErrTransformFailed` | `soleraerr` | reserved for caller-supplied transforms | caller decides | caller |
| `ErrTorn` | `segment` | record CRC mismatch (torn write) | replay truncates + DLQ entry; read returns error | replay yes |
| `ErrFull` | `segment` | segment quota full | mover compacts once, then `ErrBackpressure` | yes |
| `ErrNoSpace` | `device` | ENOSPC/EDQUOT | `OpErr`; wrapped through the chain | after freeing space |
| `ErrIO` | `device` | EIO/ENXIO/EBADF | `OpErr` | no |
| `ErrShortWrite` | `device` | short write | `OpErr` | no |
| `ErrNotFound` | `mover`/`pool`/`segment` | key absent | `OpNotFound` (0x83) | n/a |
| `ErrBusy` | `mover`/`pool` | block pinned | `OpErr` | yes after release |
| `ErrExists` | `pool` | conflicting re-Put of different bytes | `OpErr` | no |
| `ErrTooBig` | `pool` | record larger than a block | `OpErr` | no |

## No silent drops

- A failure to persist a Put returns an error; the write is not acknowledged.
- A record that fails integrity checks during replay is quarantined in the DLQ
  when one is configured, and the torn tail is truncated at the last valid
  offset.
- A record that fails integrity checks during GC compaction is moved to the
  DLQ; if the DLQ is full, GC aborts and keeps the live set intact.
- Protocol decode failures close the connection; the frame is not applied.

## Server signal

- `solerad` logs at `slog.Error` on: memory soft-limit trip (`heap_bytes`,
  `limit_bytes`), final checkpoint failure, segment close failure.
- Metrics: `backpressure_events`, `dlq_records` (JSON + Prometheus) and the OTel
  stage-latency histogram `solera_stage_latency_ms{stage=...}`.
