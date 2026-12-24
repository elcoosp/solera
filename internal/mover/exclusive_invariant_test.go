package mover

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestExclusiveInvariant is the I1 gate: under concurrent promote, demote,
// delete and put, every read must observe the bytes that were written and the
// arena must never be overwritten while a demotion is reading from it. Run
// with -race. Filed red at SO-P0-01 (see docs/AUDIT.md H01): DemoteOne releases
// m.mu before seg.Append reads the arena slice, so a concurrent alloc can zero
// or repopulate the block mid-write.
func TestExclusiveInvariant(t *testing.T) {
	dev := device.NewMemDevice(4 << 20)
	seg, err := segment.Open(dev, 4<<20)
	if err != nil {
		t.Fatalf("open segment: %v", err)
	}
	p := pool.New(4096, 32, 4)
	m := New(p, seg)
	ctx := context.Background()

	const nkeys = 16
	keys := make([][32]byte, nkeys)
	data := make([][]byte, nkeys)
	for i := range keys {
		keys[i][0] = byte(i + 1)
		data[i] = bytes.Repeat([]byte{byte(0x40 + i)}, 4096)
		if err := m.Put(ctx, keys[i], data[i]); err != nil {
			t.Fatalf("seed put: %v", err)
		}
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	corrupt := make(chan string, 64)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for i := 0; i < nkeys; i++ {
					h, err := m.Get(ctx, keys[i])
					if err == nil {
						got, derr := m.Data(h)
						if derr == nil && !bytes.Equal(got[:len(data[i])], data[i]) {
							select {
							case corrupt <- "corrupt read":
							default:
							}
						}
						_ = m.Release(h)
					}
					_ = m.DemoteOne(ctx)
					_ = m.Delete(ctx, keys[i])
					_ = m.Put(ctx, keys[i], data[i])
				}
			}
		}()
	}

	deadline := time.After(2 * time.Second)
	select {
	case <-deadline:
	case msg := <-corrupt:
		close(stop)
		wg.Wait()
		t.Fatal(msg)
	}
	close(stop)
	wg.Wait()
	select {
	case msg := <-corrupt:
		t.Fatal(msg)
	default:
	}
}
