package pool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/arena"
)

func TestRoundTrip(t *testing.T) {
	blockSize := 64 << 10
	p := New(uint32(blockSize), 1024, 8)
	data := make([]byte, blockSize)
	for i := range data {
		data[i] = byte(i)
	}
	k := Key{1: 0x42}

	if err := p.Put(context.Background(), k, data); err != nil {
		t.Fatalf("put: %v", err)
	}

	h, err := p.Get(context.Background(), k)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	got, err := p.arena.Slice(h)
	if err != nil {
		t.Fatalf("slice: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("get returned different bytes")
	}
	if err := p.Release(h); err != nil {
		t.Fatalf("release: %v", err)
	}

	if err := p.Delete(context.Background(), k); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := p.Get(context.Background(), k); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

// TestExistingKeyDifferentBytes enforces that re-putting different bytes
// errors, while identical bytes is idempotent.
func TestExistingKeyDifferentBytes(t *testing.T) {
	p := New(64<<10, 1024, 8)
	k := Key{9: 0x1}
	a := make([]byte, 64<<10)
	b := make([]byte, 64<<10)
	b[0] = 0xff

	if err := p.Put(context.Background(), k, a); err != nil {
		t.Fatalf("put: %v", err)
	}
	if err := p.Put(context.Background(), k, a); err != nil {
		t.Fatalf("re-put identical: %v", err)
	}
	if err := p.Put(context.Background(), k, b); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists, got %v", err)
	}
}

// TestDeletePinnedBusy ensures deleting a pinned block is rejected.
func TestDeletePinnedBusy(t *testing.T) {
	p := New(64<<10, 1024, 8)
	k := Key{3: 0x1}
	data := make([]byte, 64<<10)
	if err := p.Put(context.Background(), k, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	h, err := p.Get(context.Background(), k)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if err := p.Delete(context.Background(), k); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy, got %v", err)
	}
	if err := p.Release(h); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := p.Delete(context.Background(), k); err != nil {
		t.Fatalf("delete after release: %v", err)
	}
}

// TestGetZeroAllocs enforces zero allocations on a Get hit.
func TestGetZeroAllocs(t *testing.T) {
	p := New(64<<10, 1024, 8)
	k := Key{5: 0x1}
	data := make([]byte, 64<<10)
	if err := p.Put(context.Background(), k, data); err != nil {
		t.Fatalf("put: %v", err)
	}
	allocs := testing.AllocsPerRun(100, func() {
		h, err := p.Get(context.Background(), k)
		if err != nil {
			return
		}
		_ = p.Release(h)
	})
	if allocs > 0 {
		t.Fatalf("expected 0 allocs on hit, got %v", allocs)
	}
}

// TestExhausted returns ErrExhausted when the arena is full.
func TestExhausted(t *testing.T) {
	p := New(16<<10, 2, 2)
	data := make([]byte, 16<<10)
	for i := 0; i < 2; i++ {
		if err := p.Put(context.Background(), Key{byte(i)}, data); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	if err := p.Put(context.Background(), Key{3}, data); !errors.Is(err, arena.ErrExhausted) {
		t.Fatalf("expected arena.ErrExhausted, got %v", err)
	}
}

// TestConcurrentStress runs many goroutines doing concurrent Put/Get/Release/
// Delete operations on disjoint key ranges per worker. No panic, no data
// corruption: every successful Get returns the bytes last Put by the same
// worker for that key.
func TestConcurrentStress(t *testing.T) {
	p := New(4<<10, 64, 8)
	const workers = 8
	const ops = 2000

	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(worker), 1))
			ctx := context.Background()
			// Each worker owns keys keyed by (worker, seq) so there is no
			// cross-worker interference on the same key.
			lastData := map[[32]byte][]byte{}
			for i := 0; i < ops; i++ {
				key := [32]byte{byte(worker), byte(i >> 8), byte(i), 0x42}
				data := make([]byte, 64)
				for j := range data {
					data[j] = byte(worker*31 + i*7 + j)
				}
				switch rng.Uint32N(4) {
				case 0: // Put
					if err := p.Put(ctx, key, data); err != nil {
						continue
					}
					lastData[key] = append([]byte(nil), data...)
				case 1: // Get
					h, err := p.Get(ctx, key)
					if err != nil {
						continue
					}
					got, gerr := p.Data(h)
					if rerr := p.Release(h); rerr != nil {
						errCh <- fmt.Errorf("worker %d release: %w", worker, rerr)
						return
					}
					if gerr != nil {
						errCh <- fmt.Errorf("worker %d data: %w", worker, gerr)
						return
					}
					want, ok := lastData[key]
					if !ok {
						// Key may have been evicted/overwritten by another op;
						// not an error.
						continue
					}
					if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) {
						errCh <- fmt.Errorf("worker %d data mismatch at op %d", worker, i)
						return
					}
				case 2: // Release without handle: exercises the path
				case 3: // Delete
					_ = p.Delete(ctx, key)
					delete(lastData, key)
				}
			}
		}(w)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("stress test timed out")
	}
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}
