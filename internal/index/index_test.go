package index

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"
	"unsafe"
)

// TestModelVsMap is the S03 acceptance test: the pointer-free index must
// agree with a reference map under a randomized mix of Put/Get/Delete.
func TestModelVsMap(t *testing.T) {
	idx := New(8, 1024)
	model := make(map[[32]byte]struct {
		offset     uint64
		generation uint32
	})
	rng := rand.New(rand.NewPCG(0xabcdef, 1))

	for i := 0; i < 5000; i++ {
		var key [32]byte
		binary.LittleEndian.PutUint64(key[0:8], rng.Uint64())
		binary.LittleEndian.PutUint64(key[8:16], rng.Uint64())
		binary.LittleEndian.PutUint64(key[16:24], rng.Uint64())
		binary.LittleEndian.PutUint64(key[24:32], rng.Uint64())

		switch rng.Uint32N(3) {
		case 0: // Put
			off := uint64(rng.Uint32N(1 << 20))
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
				t.Fatalf("found mismatch: index=%v map=%v", found, ok)
			}
			if found && (off != m.offset || gen != m.generation) {
				t.Fatalf("value mismatch: index=(%d,%d) map=(%d,%d)",
					off, gen, m.offset, m.generation)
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
			t.Fatalf("final verification failed for key %x", key[:4])
		}
	}
}

// TestBytesPerEntry reports the index bytes per entry and asserts the 64-byte
// budget. This is the S03 bytes-per-entry acceptance.
func TestBytesPerEntry(t *testing.T) {
	idx := New(4, 256)
	st := idx.Stats()
	t.Logf("index stats: entries=%d slots=%d bytes_per_entry=%d",
		st.Entries, st.Slots, st.BytesPerEntry)
	if st.BytesPerEntry > 64 {
		t.Fatalf("bytes per entry %d exceeds 64-byte budget", st.BytesPerEntry)
	}
	if unsafe.Sizeof(entry{}) != 48 {
		t.Fatalf("entry size %d, expected 48", unsafe.Sizeof(entry{}))
	}
}

// TestGrow keeps the index correct across table growth.
func TestGrow(t *testing.T) {
	idx := New(1, 16) // tiny to force growth
	model := make(map[[32]byte]uint64)
	rng := rand.New(rand.NewPCG(99, 1))
	for i := 0; i < 2000; i++ {
		var key [32]byte
		binary.LittleEndian.PutUint64(key[0:8], rng.Uint64())
		binary.LittleEndian.PutUint64(key[8:16], rng.Uint64())
		binary.LittleEndian.PutUint64(key[16:24], rng.Uint64())
		binary.LittleEndian.PutUint64(key[24:32], rng.Uint64())
		off := uint64(i)
		idx.Put(key, off, 1)
		model[key] = off
	}
	for key, off := range model {
		got, _, found := idx.Get(key)
		if !found || got != off {
			t.Fatalf("post-grow mismatch key %x: got %d want %d found %v", key[:4], got, off, found)
		}
	}
}
