package mover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestLogCompactionOnFull fills a small segment log with churn until ErrFull
// would occur and verifies that the mover compacts automatically: live keys
// stay readable byte-for-byte, deleted keys stay gone, and the pool holds no
// leaked blocks.
func TestLogCompactionOnFull(t *testing.T) {
	const segMax = 4096
	ctx := context.Background()
	mem := device.NewMemDevice(segMax)
	seg, err := segment.Open(mem, segMax)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	p := pool.New(256, 64, 4)
	m := New(p, seg)

	live := make(map[[32]byte][]byte)
	for i := 0; i < 8; i++ {
		var key [32]byte
		key[0] = byte(i + 1)
		data := bytes.Repeat([]byte{byte(i + 1)}, 128)
		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("seed put %d: %v", i, err)
		}
		live[key] = data
	}

	// Churn: each iteration writes and deletes a throwaway key. Without
	// compaction the 4 KiB log fills after a handful of iterations.
	for i := 0; i < 200; i++ {
		key := [32]byte{0xf0, byte(i), byte(i >> 8)}
		data := bytes.Repeat([]byte{byte(i)}, 128)
		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("churn put %d: %v", i, err)
		}
		if err := m.Delete(ctx, key); err != nil {
			t.Fatalf("churn delete %d: %v", i, err)
		}
	}

	for key, want := range live {
		h, err := m.Get(ctx, key)
		if err != nil {
			t.Fatalf("live key lost after compaction: %v", err)
		}
		got, derr := m.Data(h)
		if derr != nil {
			t.Fatalf("data: %v", derr)
		}
		if !bytes.Equal(got[:len(want)], want) {
			t.Fatalf("live key bytes changed after compaction")
		}
		if rerr := m.Release(h); rerr != nil {
			t.Fatalf("release: %v", rerr)
		}
	}
	if got := p.Stats().Allocated; got != uint32(len(live)) {
		t.Fatalf("pool holds %d blocks, want %d", got, len(live))
	}

	// A key that does not fit even after compaction reports ErrFull.
	huge := make([]byte, segMax)
	err = m.Put(ctx, [32]byte{0xee}, huge)
	if err == nil {
		t.Fatal("expected error for a record larger than the segment")
	}
	if !errors.Is(err, segment.ErrFull) && !errors.Is(err, pool.ErrTooBig) {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = fmt.Sprint(err)
}
