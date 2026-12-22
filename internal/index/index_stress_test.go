package index

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"
)

// TestStressModelVsMap runs many random Put/Get/Delete iterations to verify
// the index always agrees with a reference map, catching edge cases in open
// addressing, tombstones, and table growth.
func TestStressModelVsMap(t *testing.T) {
	for round := 0; round < 20; round++ {
		idx := New(4, 64)
		model := make(map[[32]byte]struct {
			offset     uint64
			generation uint32
		})
		rng := rand.New(rand.NewPCG(uint64(round), 0xabcdef))

		for i := 0; i < 50000; i++ {
			var key [32]byte
			binary.LittleEndian.PutUint64(key[0:8], rng.Uint64())
			binary.LittleEndian.PutUint64(key[8:16], rng.Uint64())
			binary.LittleEndian.PutUint64(key[16:24], rng.Uint64())
			binary.LittleEndian.PutUint64(key[24:32], rng.Uint64())

			switch rng.Uint32N(3) {
			case 0: // Put
				off := rng.Uint64()
				gen := uint32(rng.Uint32N(1000))
				idx.Put(key, off, gen)
				model[key] = struct {
					offset     uint64
					generation uint32
				}{off, gen}
			case 1: // Get
				off, gen, found := idx.Get(key)
				m, ok := model[key]
				if found != ok {
					t.Fatalf("round=%d iter=%d found mismatch: index=%v map=%v", round, i, found, ok)
				}
				if found && (off != m.offset || gen != m.generation) {
					t.Fatalf("round=%d iter=%d value mismatch: index=(%d,%d) map=(%d,%d)",
						round, i, off, gen, m.offset, m.generation)
				}
			case 2: // Delete
				idx.Delete(key)
				delete(model, key)
			}
		}

		// Final full verification.
		for key, m := range model {
			off, gen, found := idx.Get(key)
			if !found || off != m.offset || gen != m.generation {
				t.Fatalf("round=%d final verification failed for key %x", round, key[:4])
			}
		}
	}
}
