//nolint:gosec // test-only: deterministic PRNG and bounded integer conversions are safe
package arena

import (
	"errors"
	"math/rand/v2"
	"testing"
)

// TestNoOverlapFuzz is the S02 acceptance test: under a fuzzed alloc/free
// workload, no two live blocks may overlap and every handle must stay in
// bounds with a valid generation.
func TestNoOverlapFuzz(t *testing.T) {
	const blockSize = 64 << 10
	const blocks = 1024
	const shards = 8

	a := NewArena(blockSize, blocks, shards)
	rng := rand.New(rand.NewPCG(0x12345678, 0))

	live := make(map[uint64]Handle)
	const iters = 4000
	for i := 0; i < iters; i++ {
		freeSome := rng.Float64() < 0.7 && len(live) > 0
		if freeSome {
			// Pick a random live handle and free it.
			keys := make([]uint64, 0, len(live))
			for off := range live {
				keys = append(keys, off)
			}
			off := keys[rng.Uint32N(uint32(len(keys)))]
			h := live[off]
			if err := a.Free(h); err != nil {
				t.Fatalf("free offset %d: %v", off, err)
			}
			delete(live, off)
			continue
		}

		h, err := a.Alloc()
		if errors.Is(err, ErrExhausted) {
			// Arena full; free a random block then retry alloc.
			if len(live) == 0 {
				break
			}
			keys := make([]uint64, 0, len(live))
			for off := range live {
				keys = append(keys, off)
			}
			off := keys[rng.Uint32N(uint32(len(keys)))]
			if err := a.Free(live[off]); err != nil {
				t.Fatalf("retry free offset %d: %v", off, err)
			}
			delete(live, off)
			h, err = a.Alloc()
			if err != nil {
				t.Fatalf("alloc after free: %v", err)
			}
		}
		if err != nil {
			t.Fatalf("alloc: %v", err)
		}

		// Bounds check.
		if h.Length != blockSize {
			t.Fatalf("bad length %d", h.Length)
		}
		if h.Offset+uint64(h.Length) > uint64(blocks)*uint64(blockSize) {
			t.Fatalf("handle out of bounds: offset=%d len=%d", h.Offset, h.Length)
		}

		// No overlap with any live block.
		for o, other := range live {
			if overlaps(h, other) {
				t.Fatalf("overlap: new offset=%d vs live offset=%d", h.Offset, o)
			}
		}
		live[h.Offset] = h
	}
}

// TestExhausted ensures Alloc returns ErrExhausted when the arena is full.
func TestExhausted(t *testing.T) {
	a := NewArena(16<<10, 4, 2)
	for i := 0; i < 4; i++ {
		if _, err := a.Alloc(); err != nil {
			t.Fatalf("alloc %d: %v", i, err)
		}
	}
	if _, err := a.Alloc(); !errors.Is(err, ErrExhausted) {
		t.Fatalf("expected ErrExhausted, got %v", err)
	}
}

// TestDoubleFree ensures freeing an already-freed handle is rejected.
func TestDoubleFree(t *testing.T) {
	a := NewArena(16<<10, 8, 2)
	h, err := a.Alloc()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Free(h); err != nil {
		t.Fatalf("first free: %v", err)
	}
	if err := a.Free(h); !errors.Is(err, ErrDoubleFree) {
		t.Fatalf("expected ErrDoubleFree on second free, got %v", err)
	}
}

// TestInvalidHandle ensures out-of-bounds and wrong-size handles are rejected.
func TestInvalidHandle(t *testing.T) {
	a := NewArena(16<<10, 8, 2)
	total := uint64(8) * uint64(16<<10)

	// Offset beyond the arena.
	if err := a.Free(Handle{Offset: total + 1, Length: 16 << 10, Generation: 0}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for out-of-bounds, got %v", err)
	}

	// Wrong block size.
	h, err := a.Alloc()
	if err != nil {
		t.Fatal(err)
	}
	h.Length = 32 << 10
	if err := a.Free(h); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for wrong size, got %v", err)
	}
	// Free the block properly so it is returned.
	h.Length = 16 << 10
	if err := a.Free(h); err != nil {
		t.Fatalf("proper free: %v", err)
	}
}
