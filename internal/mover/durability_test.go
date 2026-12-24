package mover

import (
	"context"
	"fmt"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// syncCounter records how many times the device is flushed.
type syncCounter struct {
	device.Device
	syncs int
}

func (s *syncCounter) Sync() error {
	s.syncs++
	if err := s.Device.Sync(); err != nil {
		return fmt.Errorf("sync counter: %w", err)
	}
	return nil
}

// TestAckedPutIsFsynced (I2) must hold: an acknowledged Put is durable before
// the call returns. Filed red at SO-P0-01 (see docs/AUDIT.md H03): the mover
// never calls Sync on the segment device.
func TestAckedPutIsFsynced(t *testing.T) {
	mem := device.NewMemDevice(1 << 20)
	sc := &syncCounter{Device: mem}
	seg, err := segment.Open(sc, 1<<20)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	m := New(pool.New(4096, 16, 2), seg)
	if err := m.Put(context.Background(), [32]byte{7}, []byte("acknowledged")); err != nil {
		t.Fatalf("put: %v", err)
	}
	if sc.syncs == 0 {
		t.Fatalf("acknowledged Put performed 0 fsyncs on the segment device")
	}
}

// TestAckedPutSurvivesRestart (I2) must hold: a fresh mover opened over the
// same segment device recovers acknowledged writes from the log. Filed red at
// SO-P0-01 (docs/AUDIT.md H03): the mover has no log replay, so every
// acknowledged write is lost on restart.
func TestAckedPutSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	m := New(pool.New(4096, 16, 2), seg)
	key := [32]byte{7}
	if err := m.Put(ctx, key, []byte("acknowledged")); err != nil {
		t.Fatalf("put: %v", err)
	}
	// Drive the key to NVMe so the acknowledged data actually lives in the log.
	if err := m.DemoteOne(ctx); err != nil {
		t.Fatalf("demote: %v", err)
	}

	seg2, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("reopen segment: %v", err)
	}
	m2 := New(pool.New(4096, 16, 2), seg2)
	h, err := m2.Get(ctx, key)
	if err != nil {
		t.Fatalf("after restart, acknowledged key is unreadable: %v", err)
	}
	got, err := m2.Data(h)
	if err != nil || string(got[:len("acknowledged")]) != "acknowledged" {
		t.Fatalf("after restart, wrong bytes: %q err=%v", got, err)
	}
}

// TestDoublePinRelease: a block pinned twice (two Gets) must accept two
// Releases. Filed red at SO-P0-01 (docs/AUDIT.md H01): Release deletes the
// dramTo entry on the first release, so the second Release fails.
func TestDoublePinRelease(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	m := New(pool.New(4096, 8, 2), seg)
	ctx := context.Background()
	key := [32]byte{9}
	if err := m.Put(ctx, key, []byte("hello")); err != nil {
		t.Fatalf("put: %v", err)
	}
	h1, err := m.Get(ctx, key)
	if err != nil {
		t.Fatalf("first get: %v", err)
	}
	h2, err := m.Get(ctx, key)
	if err != nil {
		t.Fatalf("second get: %v", err)
	}
	if err := m.Release(h1); err != nil {
		t.Fatalf("first release: %v", err)
	}
	if err := m.Release(h2); err != nil {
		t.Fatalf("second release of twice-pinned block: %v", err)
	}
}
