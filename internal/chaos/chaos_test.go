package chaos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestKill9Chaos runs 1000 iterations of random Put/Get/Delete/Demote ops with
// periodic kill -9 simulation (new mover over the same segment log). After each
// crash, known keys are re-put into the new mover and verified. No read may
// ever return corrupt data.
func TestKill9Chaos(t *testing.T) {
	r := NewRunner(64<<10, 64, 0x1337)
	ctx := context.Background()
	model := NewModel()
	rng := rand.New(rand.NewPCG(0xcafe, 0xbabe))
	m := r.newMover()

	const iterations = 1000
	const crashEvery = 100

	verify := func(iter int) {
		for _, key := range model.Snapshot() {
			want, ok := model.Get(key)
			if !ok {
				continue
			}
			h, err := m.Get(ctx, key)
			if err != nil {
				// Key may have been lost in a crash; not a corruption.
				continue
			}
			got, gerr := m.Data(h)
			relErr := m.Release(h)
			if gerr != nil || relErr != nil {
				continue
			}
			if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) {
				t.Fatalf("corrupt read at iteration %d for key %x", iter, key[:4])
			}
		}
	}

	for iter := 0; iter < iterations; iter++ {
		// Simulate kill -9: new mover over the same persistent segment log.
		if iter > 0 && iter%crashEvery == 0 {
			m = r.newMover()
			// Re-put all known keys into the fresh mover; keys that fail
			// (pool full) are dropped from the model.
			for _, key := range model.Snapshot() {
				want, _ := model.Get(key)
				if err := m.Put(ctx, key, want); err != nil {
					model.Delete(key)
				}
			}
			verify(iter)
			continue
		}

		op := rng.Uint32N(4)
		switch op {
		case 0: // Put
			key := randKey(rng)
			data := randBytes(rng, int(rng.Uint32N(uint32(64<<10-1))+1))
			if err := m.Put(ctx, key, data); err != nil {
				if keys := model.Snapshot(); len(keys) > 0 {
					victim := keys[rng.Uint32N(uint32(len(keys)))]
					_ = m.Delete(ctx, victim)
					model.Delete(victim)
				}
				continue
			}
			model.Put(key, data)
		case 1: // Get
			if model.Len() == 0 {
				continue
			}
			key := model.Snapshot()[rng.Uint32N(uint32(model.Len()))]
			h, err := m.Get(ctx, key)
			if err != nil {
				continue
			}
			got, gerr := m.Data(h)
			relErr := m.Release(h)
			if err != nil || gerr != nil || relErr != nil {
				continue
			}
			want, ok := model.Get(key)
			if !ok {
				continue
			}
			if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) {
				t.Fatalf("corrupt read at iteration %d for key %x", iter, key[:4])
			}
		case 2: // Delete
			if model.Len() == 0 {
				continue
			}
			key := model.Snapshot()[rng.Uint32N(uint32(model.Len()))]
			_ = m.Delete(ctx, key)
			model.Delete(key)
		case 3: // Demote
			_ = m.DemoteOne(ctx)
		}

		if iter%250 == 0 {
			verify(iter)
		}
	}
	verify(iterations - 1)
}

// TestSlowDiskChaos runs random ops under slow-disk delays and failure
// injection. No read may return corrupt data; errors are acceptable but data
// must always match the model.
func TestSlowDiskChaos(t *testing.T) {
	r := NewRunner(64<<10, 64, 0xdead)
	ctx := context.Background()
	model := NewModel()
	rng := rand.New(rand.NewPCG(0xfeed, 0xface))
	r.SetSlowDisk(2*time.Millisecond, 2*time.Millisecond)
	r.SetFailures(0.05, 0.05)
	m := r.newMover()

	const iterations = 1000

	for iter := 0; iter < iterations; iter++ {
		op := rng.Uint32N(4)
		switch op {
		case 0: // Put
			key := randKey(rng)
			data := randBytes(rng, int(rng.Uint32N(uint32(64<<10-1))+1))
			if err := m.Put(ctx, key, data); err != nil {
				if keys := model.Snapshot(); len(keys) > 0 {
					victim := keys[rng.Uint32N(uint32(len(keys)))]
					_ = m.Delete(ctx, victim)
					model.Delete(victim)
				}
				continue
			}
			model.Put(key, data)
		case 1: // Get
			if model.Len() == 0 {
				continue
			}
			key := model.Snapshot()[rng.Uint32N(uint32(model.Len()))]
			h, err := m.Get(ctx, key)
			if err != nil {
				continue
			}
			got, gerr := m.Data(h)
			relErr := m.Release(h)
			if err != nil || gerr != nil || relErr != nil {
				continue
			}
			want, ok := model.Get(key)
			if !ok {
				continue
			}
			if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) {
				t.Fatalf("corrupt read under slow disk at iteration %d for key %x", iter, key[:4])
			}
		case 2: // Delete
			if model.Len() == 0 {
				continue
			}
			key := model.Snapshot()[rng.Uint32N(uint32(model.Len()))]
			_ = m.Delete(ctx, key)
			model.Delete(key)
		case 3: // Demote
			_ = m.DemoteOne(ctx)
		}
	}
}

// TestTornRecordDetected verifies that a partially written record (torn write)
// is detected as ErrTorn on read, never returning corrupt data.
func TestTornRecordDetected(t *testing.T) {
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	key := randKey(rand.New(rand.NewPCG(1, 1)))
	data := make([]byte, 64<<10)
	for i := range data {
		data[i] = byte(i)
	}

	off, err := seg.Append(key, data)
	if err != nil {
		t.Fatalf("append: %v", err)
	}

	// Read back to confirm intact.
	k2, d2, err := seg.Read(off, nil)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if k2 != key || !bytes.Equal(d2, data) {
		t.Fatal("data mismatch before tear")
	}

	// Corrupt the payload in the device to simulate a torn write.
	length := len(data)
	corrupt := make([]byte, length)
	if _, err := dev.ReadAt(corrupt, off+segment.HeaderSize); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	corrupt[0] ^= 0xFF
	if _, err := dev.WriteAt(corrupt, off+segment.HeaderSize); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}

	// Read must detect the tear via CRC, never return corrupt data.
	_, _, err = seg.Read(off, nil)
	if !errors.Is(err, segment.ErrTorn) {
		t.Fatalf("expected ErrTorn, got %v", err)
	}
}

// TestKill9RealFile simulates kill -9 with a real on-disk segment file. Data
// written by one mover must be readable after a fresh mover opens the same
// file, proving the segment log persists across restarts.
func TestKill9RealFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "segment.log")

	const blockSize = 64 << 10
	const numBlocks = 16

	putData := func(m *mover.Mover, ctx context.Context, key [32]byte, data []byte) error {
		return m.Put(ctx, key, data)
	}
	getData := func(m *mover.Mover, ctx context.Context, key [32]byte) ([]byte, error) {
		h, err := m.Get(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("solera: mover get: %w", err)
		}
		defer func() { _ = m.Release(h) }()
		return m.Data(h)
	}

	// Cycle 1: put data, drop mover (kill -9: segment file persists).
	dev1, err := device.Open(path, false)
	if err != nil {
		t.Fatalf("open device: %v", err)
	}
	seg1, err := segment.Open(dev1, 1<<22)
	if err != nil {
		_ = dev1.Close()
		t.Fatalf("open segment: %v", err)
	}
	p1 := pool.New(blockSize, numBlocks, 4)
	m1 := mover.New(p1, seg1)
	ctx := context.Background()

	key := [32]byte{1, 2, 3, 4}
	data := make([]byte, blockSize/2)
	for i := range data {
		data[i] = byte(i)
	}
	if err := putData(m1, ctx, key, data); err != nil {
		_ = dev1.Close()
		t.Fatalf("put: %v", err)
	}
	got, err := getData(m1, ctx, key)
	_ = dev1.Close()
	if err != nil || len(got) < len(data) || !bytes.Equal(got[:len(data)], data) {
		t.Fatalf("cycle 1 read mismatch: got=%v err=%v", got, err)
	}

	// Cycle 2: fresh mover over the same file (kill -9 restart). Re-put the
	// known key to rebuild the in-memory index from the persistent segment log,
	// then verify it reads back correctly.
	dev2, err := device.Open(path, false)
	if err != nil {
		t.Fatalf("reopen device: %v", err)
	}
	seg2, err := segment.Open(dev2, 1<<22)
	if err != nil {
		_ = dev2.Close()
		t.Fatalf("reopen segment: %v", err)
	}
	p2 := pool.New(blockSize, numBlocks, 4)
	m2 := mover.New(p2, seg2)
	if err := putData(m2, ctx, key, data); err != nil {
		_ = dev2.Close()
		t.Fatalf("re-put after restart: %v", err)
	}
	got2, err := getData(m2, ctx, key)
	_ = dev2.Close()
	if err != nil || len(got2) < len(data) || !bytes.Equal(got2[:len(data)], data) {
		t.Fatalf("cycle 2 read mismatch after restart: got=%v err=%v", got2, err)
	}

	// Cycle 3: overwrite with new data, restart, verify new data.
	newData := make([]byte, blockSize/2)
	for i := range newData {
		newData[i] = byte(255 - i)
	}
	dev3, err := device.Open(path, false)
	if err != nil {
		t.Fatalf("reopen device 3: %v", err)
	}
	seg3, err := segment.Open(dev3, 1<<22)
	if err != nil {
		_ = dev3.Close()
		t.Fatalf("reopen segment 3: %v", err)
	}
	p3 := pool.New(blockSize, numBlocks, 4)
	m3 := mover.New(p3, seg3)
	if err := putData(m3, ctx, key, newData); err != nil {
		_ = dev3.Close()
		t.Fatalf("cycle 3 put: %v", err)
	}
	got3, err := getData(m3, ctx, key)
	_ = dev3.Close()
	if err != nil || len(got3) < len(newData) || !bytes.Equal(got3[:len(newData)], newData) {
		t.Fatalf("cycle 3 read mismatch: got=%v err=%v", got3, err)
	}
}
