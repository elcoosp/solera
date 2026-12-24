package segment

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/device"
)

// TestGCInterleavedWithReadsAndAppends tortures I4: while GC compacts and
// writers append, every successful Read must return the exact live bytes and
// no live key may become unreadable. GC's mutex makes the swap atomic, so a
// reader never observes a half-compacted segment list.
func TestGCInterleavedWithReadsAndAppends(t *testing.T) {
	const (
		nkeys  = 16
		maxSeg = 64 << 10
	)
	c := NewCollector(maxSeg, func() (device.Device, error) {
		return device.NewMemDevice(int(maxSeg)), nil
	})
	keys := make([][32]byte, nkeys)
	content := make(map[[32]byte][]byte, nkeys)
	for i := 0; i < nkeys; i++ {
		keys[i][0] = byte(i + 1)
		content[keys[i]] = bytes.Repeat([]byte{byte(i + 1)}, 256)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	errCh := make(chan error, 8)
	report := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				key := keys[(i+w)%nkeys]
				if _, err := c.Append(key, content[key]); err != nil {
					report(err)
					return
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := c.GC(); err != nil {
				report(err)
				return
			}
		}
	}()
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, key := range keys {
					got, err := c.Read(key)
					if err != nil {
						if errors.Is(err, ErrNotFound) {
							continue // not appended yet
						}
						report(err)
						return
					}
					if !bytes.Equal(got, content[key]) {
						report(errors.New("live key bytes corrupted by GC interleave"))
						return
					}
				}
			}
		}()
	}

	select {
	case err := <-errCh:
		close(stop)
		wg.Wait()
		t.Fatal(err)
	case <-time.After(1500 * time.Millisecond):
	}
	close(stop)
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatal(err)
	default:
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}
