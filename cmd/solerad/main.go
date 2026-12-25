// Command solerad is the Solera storage engine server: a Unix domain socket
// service exposing Put/Get/Release/Delete via a binary protocol, with an HTTP
// metrics endpoint at /metrics and /debug/pprof on a separate listener.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/elcoosp/solera/internal/arena"
	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/dlq"
	"github.com/elcoosp/solera/internal/metrics"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/proto"
	"github.com/elcoosp/solera/internal/segment"
	"github.com/elcoosp/solera/internal/soleraerr"
)

var (
	socket      = flag.String("socket", "/tmp/solerad.sock", "UDS socket path")
	blockSize   = flag.Uint("block-size", 64<<10, "DRAM block size in bytes")
	numBlocks   = flag.Uint("num-blocks", 64, "number of DRAM blocks")
	segPath     = flag.String("segment", "", "segment log file path (empty = in-memory)")
	segMax      = flag.Uint64("segment-max", 256<<10, "segment max size in bytes")
	metricsAddr = flag.String("metrics-addr", "127.0.0.1:2112", "metrics HTTP listen address")
	blockProf   = flag.Int("block-profile-rate", 0, "block profiler rate (samples per nanosecond, 0=off)")
	mutexProf   = flag.Int("mutex-profile-fraction", 0, "mutex profiler fraction (1/all mutexes, 0=off)")
	connRate    = flag.Float64("conn-rate", 0, "per-connection request rate limit in requests/second (0 = unlimited)")
	connBurst   = flag.Int("conn-burst", 1024, "per-connection burst size for the rate limiter")
	maxConns    = flag.Int("max-conns", 1024, "maximum concurrent connections; excess connections are closed")
	ckptPath    = flag.String("checkpoint", "", "checkpoint file path (empty = no checkpointing)")
	dlqPath     = flag.String("dlq", "", "dead-letter queue file path (empty = no quarantine)")
	dlqMax      = flag.Int64("dlq-max", 64<<20, "dead-letter queue byte quota")
	memLimit    = flag.Int64("mem-limit", 0, "soft heap limit in bytes (0 = unlimited); writes are refused when 90% is reached")
)

// Server serves the binary protocol over UDS. It owns the connection set so a
// shutdown can close every connection and drain the handlers.
type Server struct {
	mover *mover.Mover

	authorize    func(net.Conn) error
	readTimeout  time.Duration
	writeTimeout time.Duration
	maxConns     int
	connRate     float64
	connBurst    int

	wg    sync.WaitGroup
	mu    sync.Mutex
	conns map[net.Conn]struct{}

	backpressure atomic.Uint64
	dlqRecords   atomic.Uint64
	dlqLen       func() uint64
	memLimited   atomic.Bool
}

// NewServer builds a server with peer-credential authorization (same UID),
// per-connection read/write deadlines, and a bounded connection count.
func NewServer(m *mover.Mover) *Server {
	return &Server{
		mover:        m,
		authorize:    authorizePeer,
		readTimeout:  30 * time.Second,
		writeTimeout: 5 * time.Second,
		maxConns:     1024,
		conns:        make(map[net.Conn]struct{}),
	}
}

func (s *Server) track(conn net.Conn, add bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		s.conns[conn] = struct{}{}
	} else {
		delete(s.conns, conn)
	}
}

func (s *Server) closeAllConns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		_ = c.Close()
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	var pins []arena.Handle
	defer func() {
		_ = conn.Close()
		for _, h := range pins {
			_ = s.mover.Release(h)
		}
	}()
	// Unblock a pending read when the server context is cancelled.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Now()) })
	defer stop()

	var limiter *tokenBucket
	if s.connRate > 0 {
		limiter = newTokenBucket(s.connRate, s.connBurst)
	}
	for {
		if s.readTimeout > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(s.readTimeout))
		}
		f, err := proto.Decode(conn)
		if err != nil {
			return
		}
		if limiter != nil && !limiter.allow(time.Now()) {
			if s.send(conn, proto.Frame{Op: proto.OpErr, Seq: f.Seq}) != nil {
				return
			}
			continue
		}
		switch f.Op {
		case proto.OpPut:
			if s.memLimited.Load() {
				if s.send(conn, proto.Frame{Op: proto.OpErr, Seq: f.Seq}) != nil {
					return
				}
				continue
			}
			if err := s.mover.Put(ctx, f.Key, f.Data); err != nil {
				op := s.errorOp(err)
				if s.send(conn, proto.Frame{Op: op, Seq: f.Seq}) != nil {
					return
				}
			} else if s.send(conn, proto.Frame{Op: proto.OpOK, Seq: f.Seq}) != nil {
				return
			}
		case proto.OpGet:
			h, err := s.mover.Get(ctx, f.Key)
			if err != nil {
				op := proto.OpErr
				if errors.Is(err, mover.ErrNotFound) {
					op = proto.OpNotFound
				}
				if s.send(conn, proto.Frame{Op: op, Seq: f.Seq}) != nil {
					return
				}
				continue
			}
			data, err := s.mover.Data(h)
			if err != nil {
				if s.send(conn, proto.Frame{Op: proto.OpErr, Seq: f.Seq}) != nil {
					return
				}
				continue
			}
			pins = append(pins, h)
			payload := make([]byte, 16+len(data))
			copy(payload, proto.EncodeHandle(h))
			copy(payload[16:], data)
			if s.send(conn, proto.Frame{Op: proto.OpData, Seq: f.Seq, Data: payload}) != nil {
				return
			}
		case proto.OpRel:
			if len(f.Data) < 16 {
				if s.send(conn, proto.Frame{Op: proto.OpErr, Seq: f.Seq}) != nil {
					return
				}
				continue
			}
			h, err := proto.DecodeHandle(f.Data[:16])
			if err != nil {
				if s.send(conn, proto.Frame{Op: proto.OpErr, Seq: f.Seq}) != nil {
					return
				}
				continue
			}
			if err := s.mover.Release(h); err != nil {
				if s.send(conn, proto.Frame{Op: proto.OpErr, Seq: f.Seq}) != nil {
					return
				}
				continue
			}
			for i, ph := range pins {
				if ph == h {
					pins = append(pins[:i], pins[i+1:]...)
					break
				}
			}
			if s.send(conn, proto.Frame{Op: proto.OpOK, Seq: f.Seq}) != nil {
				return
			}
		case proto.OpDel:
			if err := s.mover.Delete(ctx, f.Key); err != nil {
				op := s.errorOp(err)
				if s.send(conn, proto.Frame{Op: op, Seq: f.Seq}) != nil {
					return
				}
			} else if s.send(conn, proto.Frame{Op: proto.OpOK, Seq: f.Seq}) != nil {
				return
			}
		default:
			if s.send(conn, proto.Frame{Op: proto.OpErr, Seq: f.Seq}) != nil {
				return
			}
		}
	}
}

// Serve accepts connections until ctx is cancelled, then closes the listener
// and every connection, waits for handlers to finish, and returns nil.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = l.Close()
			s.closeAllConns()
		case <-done:
		}
	}()

	sem := make(chan struct{}, s.maxConns)
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				s.wg.Wait()
				return nil
			}
			return fmt.Errorf("solera: accept: %w", err)
		}
		select {
		case sem <- struct{}{}:
		default:
			// Bounded connection count: shed load by closing the new conn.
			_ = conn.Close()
			continue
		}
		if s.authorize != nil {
			if err := s.authorize(conn); err != nil {
				_ = conn.Close()
				<-sem
				continue
			}
		}
		s.track(conn, true)
		s.wg.Add(1)
		go func() {
			defer func() {
				s.track(conn, false)
				<-sem
				s.wg.Done()
			}()
			s.handle(ctx, conn)
		}()
	}
}

// tokenBucket is a per-connection rate limiter: burst tokens refilled at
// rate per second, one token per request.
type tokenBucket struct {
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newTokenBucket(rate float64, burst int) *tokenBucket {
	if burst < 1 {
		burst = 1
	}
	return &tokenBucket{rate: rate, burst: float64(burst), tokens: float64(burst)}
}

func (b *tokenBucket) allow(now time.Time) bool {
	if b.last.IsZero() {
		b.last = now
	}
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	b.last = now
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// errorOp maps a mover error onto the response opcode.
func (s *Server) errorOp(err error) proto.Op {
	switch {
	case errors.Is(err, mover.ErrNotFound):
		return proto.OpNotFound
	case errors.Is(err, soleraerr.ErrBackpressure):
		s.backpressure.Add(1)
		return proto.OpBackpressure
	case errors.Is(err, soleraerr.ErrResourceExhausted):
		return proto.OpErr
	default:
		return proto.OpErr
	}
}

// watchMemory samples the heap once per second and marks the server
// resource-limited when the soft limit is approached, so new writes are
// refused with an explicit error instead of degrading silently.
func watchMemory(ctx context.Context, limited *atomic.Bool, limit int64) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var ms runtime.MemStats
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runtime.ReadMemStats(&ms)
			over := int64(ms.HeapAlloc) > limit*9/10
			if over && !limited.Swap(true) {
				slog.Error("memory soft limit reached; refusing writes", "heap_bytes", ms.HeapAlloc, "limit_bytes", limit)
			} else if !over && limited.Swap(false) {
				slog.Info("memory pressure relieved")
			}
		}
	}
}

func (s *Server) send(conn net.Conn, f proto.Frame) error {
	if s.writeTimeout > 0 {
		_ = conn.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	}
	if err := f.Encode(conn); err != nil {
		return fmt.Errorf("solera: encode frame: %w", err)
	}
	return nil
}

func main() {
	flag.Parse()

	if *blockProf > 0 {
		runtime.SetBlockProfileRate(*blockProf)
	}
	if *mutexProf > 0 {
		runtime.SetMutexProfileFraction(*mutexProf)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)

	if err := run(ctx); err != nil {
		slog.Error("solerad", "err", err)
		stop()
		os.Exit(1)
	}
	stop()
}

func run(ctx context.Context) error {
	var dev device.Device
	var err error
	if *segPath != "" {
		dev, err = device.Open(*segPath, true)
	} else {
		dev = device.NewMemDevice(int(*segMax))
	}
	if err != nil {
		return fmt.Errorf("open segment device: %w", err)
	}
	seg, err := segment.Open(dev, int64(*segMax))
	if err != nil {
		_ = dev.Close()
		return fmt.Errorf("open segment: %w", err)
	}
	p := pool.New(uint32(*blockSize), int(*numBlocks), 8)
	var q *dlq.Queue
	if *dlqPath != "" {
		q, err = dlq.Open(*dlqPath, *dlqMax)
		if err != nil {
			_ = seg.Close()
			return fmt.Errorf("open dlq: %w", err)
		}
	}
	m, err := mover.NewWithOptions(p, seg, mover.Options{CheckpointPath: *ckptPath, DLQ: q})
	if err != nil {
		_ = seg.Close()
		return fmt.Errorf("recover mover: %w", err)
	}
	srv := NewServer(m)
	srv.maxConns = *maxConns
	if q != nil {
		srv.dlqLen = q.Len
	}
	if *memLimit > 0 {
		debug.SetMemoryLimit(*memLimit)
		go watchMemory(ctx, &srv.memLimited, *memLimit)
	}
	srv.connRate = *connRate
	srv.connBurst = *connBurst

	mc := metrics.New(p, seg.Size)
	dlqCount := srv.dlqRecords.Load
	if srv.dlqLen != nil {
		dlqCount = srv.dlqLen
	}
	mc.SetCounters(srv.backpressure.Load, dlqCount)
	var httpSrv *http.Server
	if *metricsAddr != "" {
		ln, err := net.Listen("tcp", *metricsAddr)
		if err != nil {
			return fmt.Errorf("metrics listen %s: %w", *metricsAddr, err)
		}
		httpSrv = &http.Server{
			Handler:           metrics.Handler(mc),
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("metrics serve", "err", err)
			}
		}()
	}

	// Remove a stale socket left by a previous process before binding.
	if err := os.MkdirAll(filepath.Dir(*socket), 0o700); err != nil {
		return fmt.Errorf("socket dir: %w", err)
	}
	if err := os.Remove(*socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale socket: %w", err)
	}
	l, err := net.Listen("unix", *socket)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if err := os.Chmod(*socket, 0o600); err != nil {
		_ = l.Close()
		return fmt.Errorf("chmod socket: %w", err)
	}
	defer func() { _ = os.Remove(*socket) }()

	serveErr := srv.Serve(ctx, l)
	if *ckptPath != "" {
		if cerr := m.Checkpoint(*ckptPath); cerr != nil {
			slog.Error("final checkpoint", "err", cerr)
		}
	}
	if httpSrv != nil {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = httpSrv.Shutdown(shutdownCtx)
		cancel()
	}
	if err := seg.Close(); err != nil {
		slog.Error("segment close", "err", err)
	}
	return serveErr
}
