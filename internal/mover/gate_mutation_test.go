package mover

import (
	"context"
	"fmt"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// recordingFataler captures a gate failure instead of aborting the test.
type recordingFataler struct {
	failed bool
	msg    string
}

func (r *recordingFataler) Fatalf(format string, args ...any) {
	r.failed = true
	r.msg = fmt.Sprintf(format, args...)
}

// TestExclusiveGateDetectsDuplicateBlock proves the I1 checker is not vacuous:
// a healthy state passes, and a deliberately leaked duplicate DRAM block makes
// it fail.
func TestExclusiveGateDetectsDuplicateBlock(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := pool.New(256, 8, 2)
	m := New(p, seg)
	ctx := context.Background()
	key := [32]byte{1}
	data := make([]byte, 64)
	if err := m.Put(ctx, key, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	model := map[[32]byte][]byte{key: data}

	if r := (&recordingFataler{}); true {
		verifyExclusive(r, m, p, model)
		if r.failed {
			t.Fatalf("checker rejected a healthy state: %s", r.msg)
		}
	}

	// Mutant: an extra arena block (duplicate DRAM copy / leak).
	if _, err := p.AllocBlock(); err != nil {
		t.Fatalf("mutant alloc: %v", err)
	}
	r := &recordingFataler{}
	verifyExclusive(r, m, p, model)
	if !r.failed {
		t.Fatal("exclusive gate accepted a state with a duplicate DRAM block")
	}
}

// TestZeroAllocGateDetectsAllocation proves AllocsPerRun reports a non-zero
// count for an allocating closure, so the I3 gate cannot silently pass on a
// regressed hot path.
func TestZeroAllocGateDetectsAllocation(t *testing.T) {
	var sink []byte
	allocs := testing.AllocsPerRun(100, func() {
		sink = make([]byte, 64) // escapes to sink, so it really allocates
	})
	_ = sink
	if allocs == 0 {
		t.Fatal("AllocsPerRun reported 0 for an allocating closure: the gate would be vacuous")
	}
}
