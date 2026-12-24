package mover

import (
	"context"
	"errors"
	"testing"

	"pgregory.net/rapid"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestMoverPutGetRoundTrip is a property-based test: for any key and data,
// Put followed by Get must return the exact same bytes (invariant 1).
func TestMoverPutGetRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dev := device.NewMemDevice(1 << 22)
		seg, err := segment.Open(dev, 1<<22)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		p := pool.New(64<<10, 64, 4)
		m := New(p, seg)
		ctx := context.Background()

		key := rapidKey(t)
		n := int(rapid.Uint32Range(1, 64<<10).Draw(t, "data-len"))
		data := rapidBytes(t, n)

		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		h, err := m.Get(ctx, key)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		got, err := m.Data(h)
		if err != nil {
			t.Fatalf("data: %v", err)
		}
		if err := m.Release(h); err != nil {
			t.Fatalf("release: %v", err)
		}
		if len(got) < len(data) || !bytesEqual(got[:len(data)], data) {
			t.Fatalf("get returned different bytes: want %d got %d", len(data), len(got))
		}
	})
}

// TestMoverDemotePromoteRoundTrip: after demoting to NVMe and promoting back,
// data must match (invariant 2).
func TestMoverDemotePromoteRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dev := device.NewMemDevice(1 << 22)
		seg, err := segment.Open(dev, 1<<22)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		p := pool.New(64<<10, 64, 4)
		m := New(p, seg)
		ctx := context.Background()

		key := rapidKey(t)
		n := int(rapid.Uint32Range(1, 64<<10).Draw(t, "data-len"))
		data := rapidBytes(t, n)

		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		if err := m.DemoteOne(ctx); err != nil {
			t.Fatalf("demote: %v", err)
		}
		h, err := m.Get(ctx, key)
		if err != nil {
			t.Fatalf("get after demote: %v", err)
		}
		got, err := m.Data(h)
		if err != nil {
			t.Fatalf("data: %v", err)
		}
		if err := m.Release(h); err != nil {
			t.Fatalf("release: %v", err)
		}
		if len(got) < len(data) || !bytesEqual(got[:len(data)], data) {
			t.Fatalf("promoted data mismatch: want %d got %d", len(data), len(got))
		}
	})
}

// TestMoverPinnedNeverDemoted: a pinned block is never demoted (invariant 3).
func TestMoverPinnedNeverDemoted(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dev := device.NewMemDevice(1 << 22)
		seg, err := segment.Open(dev, 1<<22)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		p := pool.New(64<<10, 64, 4)
		m := New(p, seg)
		ctx := context.Background()

		key := rapidKey(t)
		data := rapidBytes(t, 64<<10)

		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		h, err := m.Get(ctx, key) // pin
		if err != nil {
			t.Fatalf("get: %v", err)
		}

		// Try to demote many times; pinned block must survive.
		for i := 0; i < 50; i++ {
			err := m.DemoteOne(ctx)
			if err != nil {
				break // nothing else to demote
			}
		}
		got, err := m.Data(h)
		if err != nil {
			t.Fatalf("data: %v", err)
		}
		if len(got) < len(data) || !bytesEqual(got[:len(data)], data) {
			t.Fatal("pinned block data was modified or moved")
		}
		if err := m.Release(h); err != nil {
			t.Fatalf("release: %v", err)
		}
	})
}

// TestMoverDeleteThenNotFound: after Delete, Get returns ErrNotFound.
func TestMoverDeleteThenNotFound(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dev := device.NewMemDevice(1 << 22)
		seg, err := segment.Open(dev, 1<<22)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		p := pool.New(64<<10, 64, 4)
		m := New(p, seg)
		ctx := context.Background()

		key := rapidKey(t)
		data := rapidBytes(t, 64<<10)

		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		if err := m.Delete(ctx, key); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if _, err := m.Get(ctx, key); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound after delete, got %v", err)
		}
	})
}

func rapidKey(t *rapid.T) [32]byte {
	var k [32]byte
	for i := range k {
		k[i] = byte(rapid.Uint8Range(0, 255).Draw(t, "key-byte"))
	}
	return k
}

func rapidBytes(t *rapid.T, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rapid.Uint8Range(0, 255).Draw(t, "data-byte"))
	}
	return b
}
