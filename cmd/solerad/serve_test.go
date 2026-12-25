package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/proto"
	"github.com/elcoosp/solera/internal/segment"
)

func testServer(t *testing.T, configure func(*Server)) (*Server, *mover.Mover, context.CancelFunc, string, error) {
	t.Helper()
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	m := mover.New(pool.New(4096, 32, 4), seg)
	srv := NewServer(m)
	if configure != nil {
		configure(srv)
	}

	sock := fmt.Sprintf("/tmp/solera-serve-%d.sock", os.Getpid())
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		_ = l.Close()
		_ = os.Remove(sock)
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()
	return srv, m, cancel, sock, <-pollReady(done)
}

// pollReady gives the accept loop a moment to start; Serve errors surface here.
func pollReady(done chan error) chan error {
	out := make(chan error, 1)
	go func() {
		select {
		case err := <-done:
			out <- err
		case <-time.After(20 * time.Millisecond):
			out <- nil
		}
	}()
	return out
}

// TestServeGracefulShutdown: cancelling the context closes the listener and
// active connections, and Serve returns nil once handlers drain.
func TestServeGracefulShutdown(t *testing.T) {
	srv, _, cancel, sock, err := testServer(t, nil)
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	_ = srv

	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	start := time.Now()
	cancel()
	defer cancel()
	// The idle connection must be closed by the shutdown.
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if _, rerr := conn.Read(buf); rerr == nil {
		t.Fatal("expected connection to be closed on shutdown")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("shutdown took too long")
	}
}

// TestReadTimeoutClosesIdleClient: a client that connects and never sends is
// disconnected after the read timeout (slow-client guard).
func TestReadTimeoutClosesIdleClient(t *testing.T) {
	_, _, cancel, sock, err := testServer(t, func(srv *Server) {
		srv.readTimeout = 30 * time.Millisecond
	})
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	defer cancel()

	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	start := time.Now()
	if _, rerr := conn.Read(buf); rerr == nil {
		t.Fatal("expected idle client to be closed")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("idle client closed too late: %v", time.Since(start))
	}
}

// TestUnauthorizedPeerRejected: a connection that fails authorization is
// closed before any frame is processed.
func TestUnauthorizedPeerRejected(t *testing.T) {
	_, _, cancel, sock, err := testServer(t, func(srv *Server) {
		srv.authorize = func(net.Conn) error { return errors.New("denied") }
	})
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	defer cancel()

	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if _, rerr := conn.Read(buf); !errors.Is(rerr, io.EOF) && rerr == nil {
		t.Fatalf("expected rejected connection to be closed, got %v", rerr)
	}
}

// TestPeerAuthorizationAcceptsSelf verifies the default peer-credential check
// accepts a same-UID client on this platform.
func TestPeerAuthorizationAcceptsSelf(t *testing.T) {
	_, _, cancel, sock, err := testServer(t, nil)
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	defer cancel()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := authorizePeer(conn); err != nil {
		t.Fatalf("same-UID peer rejected: %v", err)
	}
}

// TestPerConnectionRateLimit: a connection exceeding its token bucket receives
// OpErr responses instead of being served.
func TestPerConnectionRateLimit(t *testing.T) {
	_, _, cancel, sock, err := testServer(t, func(srv *Server) {
		srv.connRate = 1
		srv.connBurst = 2
	})
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	defer cancel()

	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	ok, denied := 0, 0
	for seq := uint32(10); seq <= 14; seq++ {
		f := proto.Frame{Op: proto.OpGet, Seq: seq, Key: [32]byte{1}}
		if err := f.Encode(conn); err != nil {
			t.Fatalf("encode: %v", err)
		}
		r, err := proto.Decode(conn)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		switch r.Op {
		case proto.OpErr:
			denied++
		case proto.OpNotFound:
			ok++
		case proto.OpOK, proto.OpData, proto.OpPut, proto.OpGet, proto.OpDel, proto.OpRel, proto.OpBackpressure:
			t.Fatalf("unexpected response op %v", r.Op)
		}
	}
	if denied == 0 {
		t.Fatalf("expected rate limiter to deny some requests (ok=%d denied=%d)", ok, denied)
	}
}

// TestBackpressureResponse: a Put refused at a bounded limit receives
// OpBackpressure rather than a generic error or a silent drop.
func TestBackpressureResponse(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	m := mover.New(pool.New(64, 1, 1), seg)
	srv := NewServer(m)
	sock := fmt.Sprintf("/tmp/solera-bp-%d.sock", os.Getpid())
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close(); _ = os.Remove(sock) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, l) }()
	time.Sleep(30 * time.Millisecond)

	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	ops := make([]proto.Op, 0, 2)
	for seq := uint32(1); seq <= 2; seq++ {
		f := proto.Frame{Op: proto.OpPut, Seq: seq, Key: [32]byte{byte(seq)}, Data: make([]byte, 32)}
		if err := f.Encode(conn); err != nil {
			t.Fatalf("encode: %v", err)
		}
		r, err := proto.Decode(conn)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		ops = append(ops, r.Op)
	}
	if ops[0] != proto.OpOK {
		t.Fatalf("first put: got %v, want OK", ops[0])
	}
	if ops[1] != proto.OpBackpressure {
		t.Fatalf("second put on full pool: got %v, want OpBackpressure", ops[1])
	}
	if srv.backpressure.Load() == 0 {
		t.Fatal("backpressure counter not incremented")
	}
}

// TestMemoryLimitRefusesWrites: when the memory soft limit is reached the
// server refuses new writes with an error frame instead of degrading.
func TestMemoryLimitRefusesWrites(t *testing.T) {
	_, _, cancel, sock, err := testServer(t, func(srv *Server) {
		srv.memLimited.Store(true)
	})
	if err != nil {
		t.Fatalf("serve: %v", err)
	}
	defer cancel()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	f := proto.Frame{Op: proto.OpPut, Seq: 1, Key: [32]byte{1}, Data: []byte("x")}
	if err := f.Encode(conn); err != nil {
		t.Fatalf("encode: %v", err)
	}
	r, err := proto.Decode(conn)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if r.Op != proto.OpErr {
		t.Fatalf("expected OpErr under memory limit, got %v", r.Op)
	}
}

// TestMemoryWatcherTrips: the sampler marks the server limited when the heap
// exceeds 90% of the configured soft limit.
func TestMemoryWatcherTrips(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var limited atomic.Bool
	go watchMemory(ctx, &limited, 1) // 1 byte: any heap usage trips the limit
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if limited.Load() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("memory watcher did not trip")
}
