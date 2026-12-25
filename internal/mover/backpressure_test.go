package mover

import (
	"context"
	"errors"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
	"github.com/elcoosp/solera/internal/soleraerr"
)

// TestBackpressureTyped: when the DRAM pool is exhausted Put returns the typed
// ErrBackpressure sentinel and drops nothing (the rejected key is absent, the
// accepted keys are intact).
func TestBackpressureTyped(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(128, 2, 1), seg)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		var key [32]byte
		key[0] = byte(i + 1)
		if err := m.Put(ctx, key, make([]byte, 64)); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	err = m.Put(ctx, [32]byte{9}, make([]byte, 64))
	if err == nil {
		t.Fatal("expected backpressure when the pool is full")
	}
	if !errors.Is(err, soleraerr.ErrBackpressure) {
		t.Fatalf("expected ErrBackpressure, got %v", err)
	}
	if got := m.Residency([32]byte{9}); got != ResFree {
		t.Fatalf("rejected key has residency %v", got)
	}
	h, err := m.Get(ctx, [32]byte{1})
	if err != nil {
		t.Fatalf("accepted key unreadable: %v", err)
	}
	_ = m.Release(h)
}

// TestBackpressureWhenLogCannotCompact: a record that cannot fit even after
// compaction is backpressure, not message loss.
func TestBackpressureWhenLogCannotCompact(t *testing.T) {
	mem := device.NewMemDevice(512)
	seg, err := segment.Open(mem, 512)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(512, 8, 2), seg)
	err = m.Put(context.Background(), [32]byte{1}, make([]byte, 600))
	if err == nil {
		t.Fatal("expected error for oversized record")
	}
	if !errors.Is(err, soleraerr.ErrBackpressure) && !errors.Is(err, pool.ErrTooBig) {
		t.Fatalf("expected backpressure or too-big, got %v", err)
	}
}
