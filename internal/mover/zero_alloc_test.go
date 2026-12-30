package mover

import (
	"bytes"
	"context"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestZeroAllocGet is the I3 gate on the product's warm DRAM Get hit path.
// Filed red at SO-P0-01 (docs/AUDIT.md H02): the OpenTelemetry noop tracer's
// Start allocates one span per Get (1 alloc/op), while the underlying pool.Get
// hit is already 0 alloc/op.
func TestZeroAllocGet(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	m := New(pool.New(64<<10, 32, 4), seg)
	ctx := context.Background()
	key := [32]byte{3}
	data := make([]byte, 64<<10)
	if err := m.Put(ctx, key, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	allocs := testing.AllocsPerRun(1000, func() {
		h, err := m.Get(ctx, key)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if err := m.Release(h); err != nil {
			t.Fatalf("release: %v", err)
		}
	})
	if allocs > 0 {
		t.Fatalf("mover.Get DRAM hit allocates %v allocs/op, want 0", allocs)
	}
}

// TestZeroAllocPromote is the gate for SO-P9-02: the NVMe promote path (demote
// then Get from disk) must not allocate once the reusable buffers are warm.
func TestZeroAllocPromote(t *testing.T) {
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	m := New(pool.New(64<<10, 64, 4), seg)
	ctx := context.Background()
	key := [32]byte{4}
	data := bytes.Repeat([]byte{0x5a}, 64<<10)
	if err := m.Put(ctx, key, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	allocs := testing.AllocsPerRun(200, func() {
		if err := m.DemoteOne(ctx); err != nil {
			t.Fatalf("demote: %v", err)
		}
		h, err := m.Get(ctx, key)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		got, err := m.pool.Data(h)
		if err != nil {
			t.Fatalf("data: %v", err)
		}
		if !bytes.Equal(got, data) {
			t.Fatal("promoted block does not match the demoted data")
		}
		if err := m.Release(h); err != nil {
			t.Fatalf("release: %v", err)
		}
	})
	if allocs > 0 {
		t.Fatalf("mover.Get NVMe promote allocates %v allocs/op, want 0", allocs)
	}
}
