package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/proto"
	"github.com/elcoosp/solera/internal/segment"
)

func TestClientCrashFreesPins(t *testing.T) {
	socket := t.TempDir() + "/solver.sock"
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	p := pool.New(64<<10, 64, 4)
	m := mover.New(p, seg)
	srv := NewServer(m)

	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, l) }()
	time.Sleep(50 * time.Millisecond)

	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	data := make([]byte, 64<<10)
	for i := range data {
		data[i] = byte(i)
	}
	key := [32]byte{0x42}

	// Put via protocol.
	if err := protoPut(conn, key, data); err != nil {
		t.Fatalf("proto put: %v", err)
	}
	// Get pins the block.
	h, got, err := protoGet(conn, key)
	if err != nil {
		t.Fatalf("proto get: %v", err)
	}
	if !protoBytesEqual(got, data) {
		t.Fatal("get data mismatch")
	}

	// Client crash: close without releasing.
	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Pin must have been released: the block is now demotable. Poll because
	// the server releases pins asynchronously on connection close.
	demoted := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := m.DemoteOne(ctx); err == nil {
			demoted = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !demoted {
		t.Fatalf("expected demote to succeed after crash")
	}
	// Data survives demotion (promoted back on get).
	if _, err := m.Get(ctx, key); err != nil {
		t.Fatalf("get after demote: %v", err)
	}
	_ = h
}

func protoPut(conn net.Conn, key [32]byte, data []byte) error {
	f := proto.Frame{Op: proto.OpPut, Seq: 1, Key: key, Data: data}
	if err := f.Encode(conn); err != nil {
		return fmt.Errorf("solera: encode put frame: %w", err)
	}
	r, err := proto.Decode(conn)
	if err != nil {
		return fmt.Errorf("solera: decode put response: %w", err)
	}
	if r.Op != proto.OpOK {
		return protoErr(r.Op)
	}
	return nil
}

func protoGet(conn net.Conn, key [32]byte) (proto.Handle, []byte, error) {
	f := proto.Frame{Op: proto.OpGet, Seq: 2, Key: key}
	if err := f.Encode(conn); err != nil {
		return proto.Handle{}, nil, fmt.Errorf("solera: encode get frame: %w", err)
	}
	r, err := proto.Decode(conn)
	if err != nil {
		return proto.Handle{}, nil, fmt.Errorf("solera: decode get response: %w", err)
	}
	if len(r.Data) < 16 {
		return proto.Handle{}, nil, protoErr(r.Op)
	}
	h, err := proto.DecodeHandle(r.Data[:16])
	if err != nil {
		return proto.Handle{}, nil, fmt.Errorf("solera: decode handle: %w", err)
	}
	return h, r.Data[16:], nil
}

func protoErr(op proto.Op) error {
	switch op { //nolint:exhaustive // only error ops are enumerated; anything else is an error
	case proto.OpErr:
		return errors.New("server error")
	case proto.OpNotFound:
		return errors.New("not found")
	case proto.OpPut, proto.OpGet, proto.OpDel, proto.OpRel, proto.OpOK, proto.OpData:
		return errors.New("unexpected response")
	}
	return errors.New("unexpected response")
}

func protoBytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
