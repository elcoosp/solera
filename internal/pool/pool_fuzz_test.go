package pool

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
)

// FuzzPool exercises Put/Get/Release/Delete with arbitrary inputs to ensure
// the DRAM pool never panics, never corrupts data, and maintains invariants
// under fuzzed workloads.
func FuzzPool(f *testing.F) {
	// Seed corpus: minimal valid inputs.
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 0, 0, 0, 0, 0})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 8 {
			return
		}
		p := New(64<<10, 256, 4)
		ctx := context.Background()
		pos := 0
		readU64 := func() uint64 {
			if uint64(pos)+8 > uint64(len(data)) {
				pos = 0
			}
			v := binary.LittleEndian.Uint64(data[pos : pos+8])
			pos += 8
			return v
		}
		readBytes := func(n int) []byte {
			b := make([]byte, n)
			for i := range b {
				b[i] = byte(readU64())
			}
			return b
		}

		type entry struct {
			key  Key
			data []byte
			live bool
		}
		var entries []entry

		for iter := 0; iter < 100; iter++ {
			op := readU64() % 4
			switch op {
			case 0: // Put
				var k Key
				binary.LittleEndian.PutUint64(k[0:8], readU64())
				binary.LittleEndian.PutUint64(k[8:16], readU64())
				binary.LittleEndian.PutUint64(k[16:24], readU64())
				binary.LittleEndian.PutUint64(k[24:32], readU64())
				d := readBytes(int(readU64() % (64 << 10)))
				if err := p.Put(ctx, k, d); err != nil {
					continue
				}
				entries = append(entries, entry{key: k, data: d, live: true})
			case 1: // Get
				if len(entries) == 0 {
					continue
				}
				e := entries[readU64()%uint64(len(entries))]
				if !e.live {
					continue
				}
				h, err := p.Get(ctx, e.key)
				if err != nil {
					continue
				}
				got, err := p.arena.Slice(h)
				if err != nil {
					_ = p.Release(h)
					continue
				}
				if len(got) < len(e.data) || !bytesEqual(got[:len(e.data)], e.data) {
					t.Fatalf("get data mismatch for key %x", e.key[:4])
				}
				if err := p.Release(h); err != nil {
					t.Fatalf("release: %v", err)
				}
			case 2: // Delete
				if len(entries) == 0 {
					continue
				}
				e := entries[readU64()%uint64(len(entries))]
				if !e.live {
					continue
				}
				delErr := p.Delete(ctx, e.key)
				if delErr != nil && !errors.Is(delErr, ErrBusy) && !errors.Is(delErr, ErrNotFound) {
					t.Fatalf("delete unexpected error: %v", delErr)
				}
				if delErr == nil || errors.Is(delErr, ErrNotFound) {
					// Mark all entries for this key as not live (Put is idempotent,
					// so there may be duplicates).
					for i := range entries {
						if entries[i].key == e.key {
							entries[i].live = false
						}
					}
				}
			case 3: // Release a random pinned entry
				if len(entries) == 0 {
					continue
				}
				e := entries[readU64()%uint64(len(entries))]
				if !e.live {
					continue
				}
				h, err := p.Get(ctx, e.key)
				if err != nil {
					continue
				}
				if err := p.Release(h); err != nil {
					t.Fatalf("release: %v", err)
				}
			}
		}
	})
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
