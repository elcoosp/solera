package mover

import (
	"bytes"
	"context"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestRebuildDeterministic is the I5 gate: replaying the same log into two
// fresh movers reproduces the exact same metadata (key -> log offset, tier) and
// the exact same readable data for every live key.
func TestRebuildDeterministic(t *testing.T) {
	ctx := context.Background()
	dev := device.NewMemDevice(4 << 20)
	seg, err := segment.Open(dev, 4<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(4096, 32, 4), seg)

	want := make(map[[32]byte][]byte)
	for i := 0; i < 12; i++ {
		var key [32]byte
		key[0] = byte(i + 1)
		data := bytes.Repeat([]byte{byte(i + 1)}, 100+i)
		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
		want[key] = data
		if i%3 == 0 {
			if err := m.DemoteOne(ctx); err != nil {
				t.Fatalf("demote %d: %v", i, err)
			}
		}
		if i%5 == 0 {
			if err := m.Delete(ctx, [32]byte{byte(i + 1)}); err != nil {
				t.Fatalf("delete %d: %v", i, err)
			}
			delete(want, [32]byte{byte(i + 1)})
		}
	}

	rebuild := func() *Mover {
		s, err := segment.Open(dev, 4<<20)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		return New(pool.New(4096, 32, 4), s)
	}
	a := rebuild()
	b := rebuild()

	// Identical metadata after replay.
	if len(a.meta) != len(b.meta) {
		t.Fatalf("rebuilt metadata sizes differ: %d vs %d", len(a.meta), len(b.meta))
	}
	for key, ma := range a.meta {
		mb := b.meta[key]
		if mb == nil {
			t.Fatalf("key %x missing from second rebuild", key[:4])
		}
		if ma.tier != mb.tier || ma.nvme != mb.nvme || ma.gen != mb.gen {
			t.Fatalf("key %x rebuilt differently: %+v vs %+v", key[:4], ma, mb)
		}
	}

	// Every live key reads back byte-identical after both rebuilds.
	for key, data := range want {
		for _, mv := range []*Mover{a, b} {
			h, err := mv.Get(ctx, key)
			if err != nil {
				t.Fatalf("get after rebuild: %v", err)
			}
			got, derr := mv.Data(h)
			if derr != nil {
				t.Fatalf("data: %v", derr)
			}
			if !bytes.Equal(got[:len(data)], data) {
				t.Fatalf("rebuild changed bytes for key %x", key[:4])
			}
			if err := mv.Release(h); err != nil {
				t.Fatalf("release: %v", err)
			}
		}
	}
}
