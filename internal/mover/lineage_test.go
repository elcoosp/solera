package mover

import (
	"context"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestLineageTracePropagates: every record carries a non-zero trace ID that
// survives demotion, promotion, compaction and a full replays.
func TestLineageTracePropagates(t *testing.T) {
	ctx := context.Background()
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(4096, 16, 2), seg)
	key := [32]byte{7}
	if err := m.Put(ctx, key, []byte("payload")); err != nil {
		t.Fatalf("put: %v", err)
	}
	trace1, ok := m.TraceID(key)
	if !ok || trace1 == ([segment.TraceIDSize]byte{}) {
		t.Fatalf("trace id missing after put: ok=%v id=%x", ok, trace1)
	}
	if err := m.DemoteOne(ctx); err != nil {
		t.Fatalf("demote: %v", err)
	}
	h, err := m.Get(ctx, key)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	_ = m.Release(h)
	if got, _ := m.TraceID(key); got != trace1 {
		t.Fatalf("trace id changed by promote: %x vs %x", got, trace1)
	}
	if err := m.Compact(); err != nil {
		t.Fatalf("compact: %v", err)
	}
	if got, _ := m.TraceID(key); got != trace1 {
		t.Fatalf("trace id changed by compaction: %x vs %x", got, trace1)
	}

	seg2, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	m2 := New(pool.New(4096, 16, 2), seg2)
	if got, ok := m2.TraceID(key); !ok || got != trace1 {
		t.Fatalf("trace id lost on replay: ok=%v %x vs %x", ok, got, trace1)
	}

	// A different key gets a different trace id.
	key2 := [32]byte{8}
	if err := m2.Put(ctx, key2, []byte("other")); err != nil {
		t.Fatalf("put2: %v", err)
	}
	trace2, _ := m2.TraceID(key2)
	if trace2 == trace1 {
		t.Fatalf("distinct keys share a trace id")
	}
}
