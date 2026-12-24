package arena

import (
	"testing"
)

// FuzzArena drives random alloc/free sequences and checks the arena invariant:
// live blocks never overlap, every block is zeroed on allocation, and a live
// block's bytes are never modified by other allocations or frees.
func FuzzArena(f *testing.F) {
	f.Add([]byte{1, 1, 1, 0, 2, 1})
	f.Add([]byte{0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		const (
			blockSize = 64
			numBlocks = 16
		)
		a := NewArena(blockSize, numBlocks, 4)
		live := map[Handle]byte{}
		next := byte(1)
		check := func() {
			hs := make([]Handle, 0, len(live))
			for h := range live {
				hs = append(hs, h)
			}
			for i := range hs {
				for j := i + 1; j < len(hs); j++ {
					if overlaps(hs[i], hs[j]) {
						t.Fatalf("live handles overlap: %+v %+v", hs[i], hs[j])
					}
				}
			}
			for h, pattern := range live {
				b, err := a.Slice(h)
				if err != nil {
					t.Fatalf("slice of live handle: %v", err)
				}
				if len(b) != blockSize {
					t.Fatalf("slice length %d, want %d", len(b), blockSize)
				}
				for i := range b {
					if b[i] != pattern {
						t.Fatalf("live block byte %d changed: got %d want %d", i, b[i], pattern)
					}
				}
			}
		}
		for _, op := range data {
			switch op % 3 {
			case 0, 1: // allocate
				h, err := a.Alloc()
				if err != nil {
					check()
					continue
				}
				b, err := a.Slice(h)
				if err != nil {
					t.Fatalf("slice: %v", err)
				}
				for i := range b {
					if b[i] != 0 {
						t.Fatalf("allocated block not zeroed at byte %d", i)
					}
				}
				pattern := next
				next++
				if next == 0 {
					next = 1
				}
				for i := range b {
					b[i] = pattern
				}
				live[h] = pattern
			case 2: // free a random live handle
				for h := range live {
					if err := a.Free(h); err != nil {
						t.Fatalf("free live handle: %v", err)
					}
					delete(live, h)
					break
				}
			}
			check()
		}
	})
}
