# Solera — Security notes (SO-P5-03)

## Transport and authentication

- The data path listens on a Unix domain socket (`-socket`), `chmod 0600`, in a
  directory created with mode 0700.
- Every accepted connection is checked against the server's own UID via peer
  credentials (`LOCAL_PEERCRED` on macOS, `SO_PEERCRED` on Linux, through
  `golang.org/x/sys/unix`). A connection from another UID is closed before a
  single frame is read (`cmd/solerad/peercred_*.go`, `TestUnauthorizedPeerRejected`).
- Platforms without peer-credential support refuse connections rather than
  accepting them unauthenticated (`peercred_other.go`).
- There is no TCP data listener and no mTLS; the metrics/pprof HTTP listener is
  loopback-only by default (`-metrics-addr 127.0.0.1:2112`) and is a separate
  listener from the data path.
- A stale socket file left by a crashed server is removed before binding; the
  socket directory is created if missing.

## Frame and resource limits

- Frame data is capped at `proto.MaxData` (1 MiB) on both Encode and Decode;
  oversized frames are rejected before any allocation. Undefined opcodes and bad
  magic are rejected. Truncated frames return an error, never a partial success.
- Per-connection read deadline (`readTimeout` 30 s) and per-response write
  deadline (`writeTimeout` 5 s); an idle or slow client is disconnected.
- Concurrent connections are bounded (`maxConns` 1024); excess connections are
  closed instead of spawning unbounded handler goroutines.
- Optional per-connection token bucket (`-conn-rate` requests/s, `-conn-burst`);
  over-limit requests receive `OpErr`. Off by default.
- Client-side: in-flight requests are bounded (`maxPending` 128) and each call
  has a deadline (context deadline or 5 s default).

## Tenant isolation (I6)

Solera v0.1 is single-tenant: one server, one namespace, one UID. Any client
accepted by the peer-credential check shares the same key space; there is no
per-client namespace and no isolation guarantee between same-UID clients.
Multi-tenant isolation is out of scope for v0.1 and would require a key prefix
plus authorization on Get/Delete.

## Files and paths

- The segment log is a single file given by `-segment` (or an in-memory device).
  It is opened with `O_CREATE|O_RDWR` and mode 0600; the path is not sanitised
  beyond the operator-supplied flag (the server does not accept paths from
  clients).
- The socket path is operator-supplied and is unlinked before listen and on exit.

## Errors

- `ENOSPC`/`EDQUOT` → `device.ErrNoSpace`, `EIO`/`ENXIO`/`EBADF` → `device.ErrIO`,
  short writes → `device.ErrShortWrite`. Errors are wrapped with `%w` and reach
  the caller; no hot-path error is swallowed.

## Dependency and vulnerability scan

`govulncheck@v1.11.0 ./...` (pinned in the Makefile and CI):

```
No vulnerabilities found.
Your code is affected by 0 vulnerabilities.
This scan also found 0 vulnerabilities in packages you import and 1
vulnerability in modules you require, but your code doesn't appear to call these
vulnerabilities.
```

## Checklist

- [x] Frame size limit enforced on encode and decode
- [x] Undefined opcodes and bad magic rejected
- [x] Per-connection read/write deadlines
- [x] Bounded connection count and in-flight request count
- [x] Peer-credential authorization on UDS (same UID)
- [x] Metrics/pprof on a separate loopback listener
- [x] No client-supplied filesystem paths
- [x] govulncheck clean (pinned version)
- [x] Tenant isolation verdict documented (single-tenant, not multi-tenant)
- [x] Per-connection rate limiting (`-conn-rate` / `-conn-burst`; opt-in)
