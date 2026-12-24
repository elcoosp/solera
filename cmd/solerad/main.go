// Command solerad is the Solera storage engine server: a Unix domain socket
// service exposing Put/Get/Release/Delete via a binary protocol, with an HTTP
// metrics endpoint at /metrics and /debug/pprof.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/elcoosp/solera/internal/arena"
	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/metrics"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/proto"
	"github.com/elcoosp/solera/internal/segment"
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
)

type Server struct {
	mu    sync.Mutex
	mover *mover.Mover
}

func NewServer(m *mover.Mover) *Server {
	return &Server{mover: m}
}

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	var pins []arena.Handle
	defer func() {
		_ = conn.Close()
		for _, h := range pins {
			_ = s.mover.Release(h)
		}
	}()

	for {
		f, err := proto.Decode(conn)
		if err != nil {
			return
		}
		switch f.Op {
		case proto.OpPut:
			if err := s.mover.Put(ctx, f.Key, f.Data); err != nil {
				_ = s.send(conn, proto.Frame{Op: proto.OpErr})
			} else {
				_ = s.send(conn, proto.Frame{Op: proto.OpOK})
			}
		case proto.OpGet:
			h, err := s.mover.Get(ctx, f.Key)
			if err != nil {
				op := proto.OpErr
				if errors.Is(err, mover.ErrNotFound) {
					op = proto.OpNotFound
				}
				_ = s.send(conn, proto.Frame{Op: op})
				continue
			}
			data, err := s.mover.Data(h)
			if err != nil {
				_ = s.send(conn, proto.Frame{Op: proto.OpErr})
				continue
			}
			s.mu.Lock()
			pins = append(pins, h)
			s.mu.Unlock()
			payload := append(proto.EncodeHandle(h), data...)
			_ = s.send(conn, proto.Frame{Op: proto.OpData, Data: payload})
		case proto.OpRel:
			if len(f.Data) < 16 {
				_ = s.send(conn, proto.Frame{Op: proto.OpErr})
				continue
			}
			h, err := proto.DecodeHandle(f.Data[:16])
			if err != nil {
				_ = s.send(conn, proto.Frame{Op: proto.OpErr})
				continue
			}
			if err := s.mover.Release(h); err != nil {
				_ = s.send(conn, proto.Frame{Op: proto.OpErr})
				continue
			}
			s.mu.Lock()
			for i, ph := range pins {
				if ph == h {
					pins = append(pins[:i], pins[i+1:]...)
					break
				}
			}
			s.mu.Unlock()
			_ = s.send(conn, proto.Frame{Op: proto.OpOK})
		case proto.OpDel:
			if err := s.mover.Delete(ctx, f.Key); err != nil {
				_ = s.send(conn, proto.Frame{Op: proto.OpErr})
			} else {
				_ = s.send(conn, proto.Frame{Op: proto.OpOK})
			}
		case proto.OpOK, proto.OpErr, proto.OpData, proto.OpNotFound:
			_ = s.send(conn, proto.Frame{Op: proto.OpErr})
		}
	}
}

func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
				return fmt.Errorf("solera: accept: %w", err)
			}
		}
		go s.handle(ctx, conn)
	}
}

func (s *Server) send(conn net.Conn, f proto.Frame) error {
	if err := f.Encode(conn); err != nil {
		return fmt.Errorf("solera: encode frame: %w", err)
	}
	return nil
}

func main() {
	flag.Parse()

	// Optional profilers exposed via /debug/pprof on the metrics HTTP server.
	if *blockProf > 0 {
		runtime.SetBlockProfileRate(*blockProf)
	}
	if *mutexProf > 0 {
		runtime.SetMutexProfileFraction(*mutexProf)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)

	var dev device.Device
	var err error
	if *segPath != "" {
		dev, err = device.Open(*segPath, true)
	} else {
		dev = device.NewMemDevice(int(*segMax))
	}
	if err != nil {
		slog.Error("open segment device", "err", err)
		stop()
		os.Exit(1)
	}
	seg, err := segment.Open(dev, int64(*segMax))
	if err != nil {
		slog.Error("open segment", "err", err)
		stop()
		os.Exit(1)
	}
	p := pool.New(uint32(*blockSize), int(*numBlocks), 8)
	m := mover.New(p, seg)
	srv := NewServer(m)

	// Metrics HTTP endpoint (/metrics, /debug/pprof).
	mc := metrics.New(p, seg.Size)
	go func() {
		addr := *metricsAddr
		if addr == "" {
			return
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			slog.Error("metrics listen", "addr", addr, "err", err)
			return
		}
		srv := &http.Server{
			Handler:           metrics.Handler(mc),
			ReadHeaderTimeout: 10 * time.Second,
		}
		_ = srv.Serve(ln)
	}()

	// Create a private socket directory to prevent symlink attacks on /tmp.
	socketDir := filepath.Dir(*socket)
	if err := os.MkdirAll(socketDir, 0o700); err != nil {
		slog.Error("create socket dir", "err", err)
		stop()
		os.Exit(1)
	}
	if err := os.Remove(*socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("remove socket", "err", err)
		stop()
		os.Exit(1)
	}
	// Reject if a symlink reappeared at the socket path (TOCTOU guard).
	if fi, err := os.Lstat(*socket); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			slog.Error("socket path is a symlink", "path", *socket)
			stop()
			os.Exit(1)
		}
	}
	l, err := net.Listen("unix", *socket)
	if err != nil {
		slog.Error("listen", "err", err)
		stop()
		os.Exit(1)
	}
	// Restrict socket file permissions.
	if err := os.Chmod(*socket, 0o600); err != nil {
		slog.Error("chmod socket", "err", err)
		_ = l.Close()
		stop()
		os.Exit(1)
	}
	if err = srv.Serve(ctx, l); err != nil {
		slog.Error("serve", "err", err)
		_ = l.Close()
		_ = os.Remove(*socket)
		stop()
		log.Fatal(err)
	}
	_ = l.Close()
	_ = os.Remove(*socket)
	stop()
}
