package mover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

var errCrashed = errors.New("simulated crash")

// crashDevice counts write/sync operations and fails every operation from
// op `limit` onward, simulating a kill -9 at that I/O boundary.
type crashDevice struct {
	device.Device
	mu      sync.Mutex
	ops     int
	limit   int
	crashed bool
}

func (d *crashDevice) step() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.crashed {
		return errCrashed
	}
	d.ops++
	if d.limit > 0 && d.ops >= d.limit {
		d.crashed = true
		return errCrashed
	}
	return nil
}

func (d *crashDevice) WriteAt(b []byte, off int64) (int, error) {
	if err := d.step(); err != nil {
		return 0, err
	}
	n, err := d.Device.WriteAt(b, off)
	if err != nil {
		return n, fmt.Errorf("crash device write: %w", err)
	}
	return n, nil
}

func (d *crashDevice) Sync() error {
	if err := d.step(); err != nil {
		return err
	}
	if err := d.Device.Sync(); err != nil {
		return fmt.Errorf("crash device sync: %w", err)
	}
	return nil
}

func (d *crashDevice) ReadAt(b []byte, off int64) (int, error) {
	d.mu.Lock()
	crashed := d.crashed
	d.mu.Unlock()
	if crashed {
		return 0, errCrashed
	}
	n, err := d.Device.ReadAt(b, off)
	if err != nil {
		return n, fmt.Errorf("crash device read: %w", err)
	}
	return n, nil
}

// TestCrashMatrix injects a crash at every I/O boundary (200 seeded crash
// points) and asserts I2: every acknowledged Put is readable with its exact
// bytes after restart, and every acknowledged Delete stays deleted.
func TestCrashMatrix(t *testing.T) {
	const (
		seeds     = 200
		segMax    = 8 << 20
		blockSize = 4096
	)
	for seed := 0; seed < seeds; seed++ {
		mem := device.NewMemDevice(segMax)
		cd := &crashDevice{Device: mem, limit: seed + 1}
		seg, err := segment.Open(cd, segMax)
		if err != nil {
			t.Fatalf("seed %d: open segment: %v", seed, err)
		}
		m := New(pool.New(blockSize, 32, 4), seg)
		ctx := context.Background()
		rng := rand.New(rand.NewPCG(uint64(seed), 0x9e3779b9))

		acked := make(map[[32]byte][]byte)
		var order [][32]byte
		deleted := make(map[[32]byte]bool)
		// A Delete or Put that fails after its record reached the device is
		// not acknowledged but may still have taken effect (at-least-once);
		// those keys are not asserted either way.
		uncertain := make(map[[32]byte]bool)
		crashed := false

		for iter := 0; iter < 24 && !crashed; iter++ {
			var key [32]byte
			key[0] = byte(rng.Uint32N(8))
			if rng.Uint32N(4) == 0 {
				err := m.Delete(ctx, key)
				if err != nil {
					if !errors.Is(err, ErrNotFound) {
						uncertain[key] = true
					}
					if errors.Is(err, errCrashed) || errors.Is(err, segment.ErrFull) {
						crashed = true
					}
					continue
				}
				delete(acked, key)
				delete(uncertain, key)
				deleted[key] = true
				continue
			}
			n := int(rng.Uint32N(blockSize-1)) + 1
			data := make([]byte, n)
			for i := range data {
				data[i] = byte(rng.Uint32N(256))
			}
			if err := m.Put(ctx, key, data); err != nil {
				if !errors.Is(err, pool.ErrExists) {
					uncertain[key] = true
				}
				delete(deleted, key)
				if errors.Is(err, errCrashed) {
					crashed = true
				}
				continue
			}
			if _, seen := acked[key]; !seen {
				order = append(order, key)
			}
			acked[key] = data
			delete(deleted, key)
			delete(uncertain, key)
		}

		// Restart: a fresh device view over the same bytes, a fresh mover that
		// replays the log.
		cd2 := &crashDevice{Device: mem}
		seg2, err := segment.Open(cd2, segMax)
		if err != nil {
			t.Fatalf("seed %d: reopen segment: %v", seed, err)
		}
		m2 := New(pool.New(blockSize, 32, 4), seg2)
		ctx2 := context.Background()

		for _, key := range order {
			want, ok := acked[key]
			if !ok || uncertain[key] {
				continue
			}
			h, err := m2.Get(ctx2, key)
			if err != nil {
				t.Fatalf("seed %d: acknowledged Put lost after crash: %v", seed, err)
			}
			got, derr := m2.Data(h)
			if derr != nil {
				t.Fatalf("seed %d: data: %v", seed, derr)
			}
			if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) {
				t.Fatalf("seed %d: corrupt bytes after crash: key %x", seed, key[:4])
			}
			if err := m2.Release(h); err != nil {
				t.Fatalf("seed %d: release: %v", seed, err)
			}
		}
		for key := range deleted {
			if _, stillAcked := acked[key]; stillAcked || uncertain[key] {
				continue
			}
			if h, err := m2.Get(ctx2, key); err == nil {
				_ = m2.Release(h)
				t.Fatalf("seed %d: deleted key resurrected after crash", seed)
			}
		}
	}
}

// TestTornTailTruncatedOnReplay: a partially written record at the tail must
// stop replay and be truncated so subsequent appends are not lost.
func TestTornTailTruncatedOnReplay(t *testing.T) {
	mem := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(mem, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(4096, 8, 2), seg)
	ctx := context.Background()
	if err := m.Put(ctx, [32]byte{1}, []byte("first")); err != nil {
		t.Fatalf("put: %v", err)
	}
	// Write a half record at the tail (header only, no sync): simulate a torn
	// append by writing 44 zero-ish bytes with a bad CRC.
	tail := seg.Size()
	junk := make([]byte, segment.HeaderSize+8)
	if _, err := mem.WriteAt(junk, tail); err != nil {
		t.Fatalf("write junk: %v", err)
	}
	if _, err := mem.WriteAt(junk, tail); err != nil {
		t.Fatalf("write junk: %v", err)
	}
	seg2, err := segment.Open(mem, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	recs := seg2.Replay()
	if len(recs) != 1 {
		t.Fatalf("replay returned %d records, want 1 (torn tail must stop replay)", len(recs))
	}
	if seg2.Size() != tail {
		t.Fatalf("replay size = %d, want truncated to %d", seg2.Size(), tail)
	}
	m2 := New(pool.New(4096, 8, 2), seg2)
	if err := m2.Put(ctx, [32]byte{2}, []byte("second")); err != nil {
		t.Fatalf("put after truncation: %v", err)
	}
	h, err := m2.Get(ctx, [32]byte{2})
	if err != nil {
		t.Fatalf("get after truncation: %v", err)
	}
	_ = m2.Release(h)
}
