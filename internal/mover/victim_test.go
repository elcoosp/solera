package mover

import (
	"context"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestDeterministicVictim: without a policy, DemoteOne always picks the lowest
// key in byte order, independent of map iteration order.
func TestDeterministicVictim(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(256, 16, 2), seg)
	ctx := context.Background()
	for _, b := range []byte{3, 1, 2} {
		var k [32]byte
		k[0] = b
		if err := m.Put(ctx, k, make([]byte, 64)); err != nil {
			t.Fatalf("put: %v", err)
		}
	}
	if err := m.DemoteOne(ctx); err != nil {
		t.Fatalf("demote: %v", err)
	}
	if got := m.Residency([32]byte{1}); got != ResNVME {
		t.Fatalf("lowest key not chosen: residency(1)=%v", got)
	}
	if got := m.Residency([32]byte{2}); got != ResDRAM {
		t.Fatalf("residency(2)=%v, want DRAM", got)
	}
}
