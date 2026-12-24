package mover

import (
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
