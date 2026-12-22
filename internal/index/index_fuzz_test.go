package index

import (
	"encoding/binary"
	"testing"
)

// FuzzIndex exercises Put/Get/Delete with arbitrary inputs to ensure the
// pointer-free index never panics, never corrupts state, and agrees with a
// reference map under fuzzed workloads.
func FuzzIndex(f *testing.F) {
	// Seed corpus: small deterministic operation sequences.
	f.Add([]byte{0, 1, 2, 3, 4, 5})
	f.Add([]byte{0xFF, 0xFF, 0xFF, 0xFF})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 8 {
			return
		}
		idx := New(4, 64)
		model := make(map[[32]byte]struct {
			offset     uint64
			generation uint32
		})
		pos := 0
		readU64 := func() uint64 {
			if uint64(pos)+8 > uint64(len(data)) {
				pos = 0
			}
			v := binary.LittleEndian.Uint64(data[pos : pos+8])
			pos += 8
			return v
		}

		for iter := 0; iter < 100; iter++ {
			var key [32]byte
			binary.LittleEndian.PutUint64(key[0:8], readU64())
			binary.LittleEndian.PutUint64(key[8:16], readU64())
			binary.LittleEndian.PutUint64(key[16:24], readU64())
			binary.LittleEndian.PutUint64(key[24:32], readU64())

			op := readU64() % 3
			switch op {
			case 0: // Put
				off := readU64()
				gen := uint32(readU64())
				idx.Put(key, off, gen)
				model[key] = struct {
					offset     uint64
					generation uint32
				}{off, gen}
			case 1: // Get
				off, gen, found := idx.Get(key)
				m, ok := model[key]
				if found != ok {
					t.Fatalf("found mismatch: index=%v map=%v", found, ok)
				}
				if found && (off != m.offset || gen != m.generation) {
					t.Fatalf("value mismatch: index=(%d,%d) map=(%d,%d)", off, gen, m.offset, m.generation)
				}
			case 2: // Delete
				idx.Delete(key)
				delete(model, key)
			}
		}

		// Final verification: every model entry must be present.
		for key, m := range model {
			off, gen, found := idx.Get(key)
			if !found || off != m.offset || gen != m.generation {
				t.Fatalf("final verification failed for key %x", key[:4])
			}
		}
	})
}
