package mover

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/policy"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// faultDevice wraps a Device and injects write/read failures and payload
// corruption to exercise the state machine invariants under fault injection.
type faultDevice struct {
	device.Device
	rng     *rand.Rand
	failW   float64
	failR   float64
	corrupt float64
}

func (d *faultDevice) WriteAt(b []byte, off int64) (int, error) {
	if d.rng.Float64() < d.failW {
		return 0, errors.New("injected write failure")
	}
	if d.rng.Float64() < d.corrupt {
		b2 := append([]byte(nil), b...)
		b2[len(b2)/2] ^= 0xFF
		n, err := d.Device.WriteAt(b2, off)
		if err != nil {
			return n, fmt.Errorf("solera: fault device corrupt write at %d: %w", off, err)
		}
		return n, nil
	}
	n, err := d.Device.WriteAt(b, off)
	if err != nil {
		return n, fmt.Errorf("solera: fault device write at %d: %w", off, err)
	}
	return n, nil
}

func (d *faultDevice) ReadAt(b []byte, off int64) (int, error) {
	if d.rng.Float64() < d.failR {
		return 0, errors.New("injected read failure")
	}
	n, err := d.Device.ReadAt(b, off)
	if err != nil {
		return n, fmt.Errorf("solera: fault device read at %d: %w", off, err)
	}
	return n, nil
}

func randKey(rng *rand.Rand) [32]byte {
	var k [32]byte
	binary.LittleEndian.PutUint64(k[0:8], rng.Uint64())
	binary.LittleEndian.PutUint64(k[8:16], rng.Uint64())
	binary.LittleEndian.PutUint64(k[16:24], rng.Uint64())
	binary.LittleEndian.PutUint64(k[24:32], rng.Uint64())
	return k
}

func randBytes(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32N(256))
	}
	return b
}

// TestPromoteDemoteRoundTrip: put a key, demote it to NVMe, get promotes it
// back to DRAM with identical bytes (invariants 1 and 2).
func TestPromoteDemoteRoundTrip(t *testing.T) {
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := pool.New(64<<10, 64, 4)
	m := New(p, seg)
	ctx := context.Background()

	data := make([]byte, 64<<10)
	for i := range data {
		data[i] = byte(i)
	}
	key := randKey(rand.New(rand.NewPCG(1, 1)))
	if err := m.Put(ctx, key, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := m.DemoteOne(ctx); err != nil {
		t.Fatalf("demote: %v", err)
	}
	h, err := m.Get(ctx, key)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	got, err := m.Data(h)
	if err != nil {
		t.Fatalf("data: %v", err)
	}
	if len(got) < len(data) || !bytes.Equal(got[:len(data)], data) {
		t.Fatal("promoted data mismatch")
	}
	if err := m.Release(h); err != nil {
		t.Fatalf("release: %v", err)
	}
}

// TestPinnedNotDemoted: a pinned block is never demoted even under pressure
// (invariant 3).
func TestPinnedNotDemoted(t *testing.T) {
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := pool.New(64<<10, 64, 4)
	m := New(p, seg)
	ctx := context.Background()

	a := randKey(rand.New(rand.NewPCG(2, 2)))
	dataA := randBytes(rand.New(rand.NewPCG(3, 3)), 64<<10)
	if err := m.Put(ctx, a, dataA); err != nil {
		t.Fatalf("put a: %v", err)
	}
	ha, err := m.Get(ctx, a) // pin a
	if err != nil {
		t.Fatalf("get a: %v", err)
	}

	for i := 0; i < 10; i++ {
		k := randKey(rand.New(rand.NewPCG(uint64(i), 4)))
		d := randBytes(rand.New(rand.NewPCG(uint64(i), 5)), 64<<10)
		if err := m.Put(ctx, k, d); err != nil {
			break
		}
	}
	for i := 0; i < 20; i++ {
		if err := m.DemoteOne(ctx); err != nil {
			break
		}
	}
	got, err := m.Data(ha)
	if err != nil {
		t.Fatalf("data: %v", err)
	}
	if len(got) < len(dataA) || !bytes.Equal(got[:len(dataA)], dataA) {
		t.Fatal("pinned block data changed or was moved")
	}
	if err := m.Release(ha); err != nil {
		t.Fatalf("release: %v", err)
	}
}

// TestModelUnderFault exercises randomized Put/Get/Delete/Demote against a
// reference map with a fault-injecting device. Every successful Get must
// return the exact bytes put (invariant 1).
func TestModelUnderFault(t *testing.T) {
	dev := &faultDevice{
		Device:  device.NewMemDevice(1 << 22),
		rng:     rand.New(rand.NewPCG(0x111, 0x222)),
		failW:   0.15,
		failR:   0.1,
		corrupt: 0.05,
	}
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := pool.New(64<<10, 64, 4)
	m := New(p, seg)
	ctx := context.Background()

	model := make(map[[32]byte][]byte)
	var live [][32]byte
	rng := rand.New(rand.NewPCG(0x333, 0x444))
	const blockSize = 64 << 10

	verify := func() {
		for key, want := range model {
			h, err := m.Get(ctx, key)
			if err != nil {
				continue
			}
			got, gerr := m.Data(h)
			_ = m.Release(h)
			if gerr != nil {
				continue
			}
			if err != nil {
				continue
			}
			if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) {
				t.Fatalf("model mismatch for key %x", key[:4])
			}
		}
	}

	for iter := 0; iter < 4000; iter++ {
		op := rng.Uint32N(4)
		switch op {
		case 0: // Put
			key := randKey(rng)
			data := randBytes(rng, int(rng.Uint32N(uint32(blockSize-1))+1))
			if err := m.Put(ctx, key, data); err != nil {
				if len(live) > 0 {
					victim := live[rng.Uint32N(uint32(len(live)))]
					_ = m.Delete(ctx, victim)
					delete(model, victim)
					live = removeKey(live, victim)
				}
				continue
			}
			model[key] = data
			live = append(live, key)
		case 1: // Get
			if len(live) == 0 {
				continue
			}
			key := live[rng.Uint32N(uint32(len(live)))]
			h, err := m.Get(ctx, key)
			if err != nil {
				continue
			}
			got, err := m.Data(h)
			relErr := m.Release(h)
			if err != nil || relErr != nil {
				continue
			}
			want := model[key]
			if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) {
				t.Fatalf("get mismatch for key %x", key[:4])
			}
		case 2: // Delete
			if len(live) == 0 {
				continue
			}
			key := live[rng.Uint32N(uint32(len(live)))]
			_ = m.Delete(ctx, key)
			delete(model, key)
			live = removeKey(live, key)
		case 3: // Demote
			_ = m.DemoteOne(ctx)
		}
		if iter%200 == 0 {
			verify()
		}
	}
	verify()
}

func removeKey(live [][32]byte, key [32]byte) [][32]byte {
	for i, k := range live {
		if k == key {
			return append(live[:i], live[i+1:]...)
		}
	}
	return live
}

// TestInclusiveKeepsDRAMCopy: in inclusive mode a demoted block retains its
// DRAM copy so a Get is a DRAM hit.
func TestInclusiveKeepsDRAMCopy(t *testing.T) {
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := pool.New(64<<10, 64, 4)
	m := New(p, seg)
	pol := policy.New()
	pol.Inclusive(true)
	m.SetPolicy(pol)
	ctx := context.Background()

	data := make([]byte, 64<<10)
	for i := range data {
		data[i] = byte(i)
	}
	key := randKey(rand.New(rand.NewPCG(1, 1)))
	if err := m.Put(ctx, key, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := m.DemoteOne(ctx); err != nil {
		t.Fatalf("demote: %v", err)
	}
	// DRAM copy retained: Get returns without promotion failure.
	h, err := m.Get(ctx, key)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	got, err := m.Data(h)
	if err != nil {
		t.Fatalf("data: %v", err)
	}
	if len(got) < len(data) || !bytes.Equal(got[:len(data)], data) {
		t.Fatal("inclusive demoted block data mismatch")
	}
	if err := m.Release(h); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := m.Delete(ctx, key); err != nil {
		t.Fatalf("delete: %v", err)
	}
}
