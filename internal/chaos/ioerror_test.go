package chaos

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestInjectedEIOIsTyped: an injected write failure surfaces as device.ErrIO
// through the mover's error chain (no swallowed errors).
func TestInjectedEIOIsTyped(t *testing.T) {
	cd := &ChaosDevice{Device: device.NewMemDevice(1 << 20), rng: rand.New(rand.NewPCG(1, 1))}
	cd.SetFail(1.0, 0)
	seg, err := segment.Open(cd, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := mover.New(pool.New(4096, 8, 2), seg)
	err = m.Put(context.Background(), [32]byte{1}, []byte("payload"))
	if err == nil {
		t.Fatal("expected error from failing device")
	}
	if !errors.Is(err, device.ErrIO) {
		t.Fatalf("expected ErrIO in chain, got %v", err)
	}
}

// TestCapacityExhaustionIsTyped: a full backing device surfaces ErrNoSpace
// through Put and demote paths.
func TestCapacityExhaustionIsTyped(t *testing.T) {
	dev := device.NewMemDevice(1024)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := mover.New(pool.New(4096, 8, 2), seg)
	ctx := context.Background()
	if err := m.Put(ctx, [32]byte{1}, make([]byte, 900)); err != nil {
		t.Fatalf("first put: %v", err)
	}
	err = m.Put(ctx, [32]byte{2}, make([]byte, 900))
	if err == nil {
		t.Fatal("expected ErrNoSpace on overflow")
	}
	if !errors.Is(err, device.ErrNoSpace) {
		t.Fatalf("expected ErrNoSpace in chain, got %v", err)
	}
}
