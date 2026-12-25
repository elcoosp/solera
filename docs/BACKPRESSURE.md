# Backpressure semantics

Solera never drops a record at a bound. When a limit is reached the operation is
refused with a typed error (`soleraerr.ErrBackpressure`, wire opcode
`OpBackpressure = 0x84`) and the producer retries later.

## Bounded resources and their overflow behaviour

| Bound | Config | Overflow behaviour |
|---|---|---|
| DRAM pool blocks | `-block-size` × `-num-blocks` | `Put` fails with `ErrBackpressure`; nothing is evicted or dropped. The existing keys stay intact. |
| DRAM block size | `-block-size` | `Put` of a larger record fails with `pool.ErrTooBig` (not retryable). |
| Segment log quota | `-segment-max` | On `ErrFull` the mover compacts the live set once (sorted rewrite, stale records + tombstones dropped) and retries. If the live set still does not fit, `Put` fails with `ErrBackpressure`. |
| Connections | `-max-conns` (default 1024) | Excess connections are closed immediately; an accepted connection is never queued unboundedly. |
| Requests per connection | `-conn-rate` / `-conn-burst` (off by default) | Over-limit frames receive `OpErr`; the connection stays open. |
| Client in-flight requests | `maxPending = 128` | `roundTrip` fails fast with `errTooMany`; the server never sees the request. |
| Client call duration | context deadline, default 5 s | `errTimeout`; pending entry is removed, no goroutine leak. |

## Semantics

- **No silent loss.** A refused `Put`/`Delete` has not been applied: the
  write-ahead record is not appended (or, when the append failed before ack,
  the record may or may not exist after replay — the caller must not assume
  it was applied). Retrying the same `Put` is idempotent.
- **Backpressure is observable.** Every `OpBackpressure` increments the
  `solera_backpressure_events` counter exposed in `/metrics` (`backpressure_events`
  JSON field and Prometheus gauge). Stage latencies are exported as the
  `solera_stage_latency_ms` OTel histogram when a meter provider is configured.
- **Retry guidance.** Producers should treat `ErrBackpressure` (and
  `solera: backpressure`) as retryable with backoff; `ErrNoSpace`, `ErrIO` and
  `ErrSchemaIncompatible` are not retryable without operator action.
- **Memory pressure.** When `-mem-limit` is configured, breaching the soft
  memory limit refuses new writes with `soleraerr.ErrResourceExhausted` before
  the process runs out of memory; a sampler logs an error and sets a gauge
  (see `docs/ERRORS.md`).
