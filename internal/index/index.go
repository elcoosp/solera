// Package index implements a pointer-free, sharded open-addressing index.
//
// Entries live in flat slices (no pointers) so the Go GC never scans them.
// Each entry is 48 bytes, under the 64-byte budget per block. Shards are
// key-hash partitioned so the hit path never takes a global lock.
package index

import (
	"sync"
)

const (
	stateEmpty = iota
	stateOccupied
	stateTombstone

	maxLoad = 0.75

	// FNV-1a parameters.
	fnvOffset64 uint64 = 14695981039346656037
	fnvPrime64  uint64 = 1099511628211
)

// entry is a single index record. It contains no pointers.
type entry struct {
	key        [32]byte
	offset     uint64
	generation uint32
	state      uint8 // 45 bytes total, struct-aligns to 48; no pointers
}

// shard is an independent open-addressing table.
type shard struct {
	mu    sync.Mutex
	slots []entry
	mask  uint64
	count uint64 // occupied entries
}

// Index maps a 32-byte key to an offset and generation.
type Index struct {
	shards  []shard
	nshards uint64
}

// New builds an Index with shards shards and slotsPerShard slots per shard
// (rounded up to a power of two).
func New(shards int, slotsPerShard int) *Index {
	if shards <= 0 {
		shards = 1
	}
	slots := nextPow2(uint64(slotsPerShard))
	if slots < 16 {
		slots = 16
	}
	idx := &Index{
		shards:  make([]shard, shards),
		nshards: uint64(shards),
	}
	for i := range idx.shards {
		idx.shards[i] = shard{
			slots: make([]entry, slots),
			mask:  slots - 1,
		}
	}
	return idx
}

// fnv64 hashes the key using FNV-1a (no allocation).
func fnv64(key [32]byte) uint64 {
	h := fnvOffset64
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= fnvPrime64
	}
	return h
}

// Get returns the offset and generation for key, or found=false.
func (idx *Index) Get(key [32]byte) (offset uint64, generation uint32, found bool) {
	s := &idx.shards[fnv64(key)%idx.nshards]
	s.mu.Lock()
	pos, found := s.find(key)
	if found {
		e := &s.slots[pos]
		offset = e.offset
		generation = e.generation
	}
	s.mu.Unlock()
	return offset, generation, found
}

// find locates key, returning its slot and whether it is occupied.
func (s *shard) find(key [32]byte) (pos uint64, found bool) {
	h := fnv64(key) & s.mask
	var i uint64
	for i = 0; i <= s.mask; i++ {
		pos = (h + i) & s.mask
		e := &s.slots[pos]
		switch e.state {
		case stateEmpty:
			return pos, false
		case stateOccupied:
			if e.key == key {
				return pos, true
			}
		}
	}
	return h & s.mask, false
}

// Put inserts or updates key. updated is true if the stored offset/generation
// changed or a new entry was added; false if it was already identical.
func (idx *Index) Put(key [32]byte, offset uint64, generation uint32) (updated bool) {
	s := &idx.shards[fnv64(key)%idx.nshards]
	s.mu.Lock()
	inserted, changed := s.put(key, offset, generation)
	if inserted {
		s.maybeGrow()
	}
	updated = inserted || changed
	s.mu.Unlock()
	return updated
}

func (s *shard) put(key [32]byte, offset uint64, generation uint32) (inserted, changed bool) {
	var freePos uint64
	hasFree := false
	h := fnv64(key) & s.mask
	var i uint64
	for i = 0; i <= s.mask; i++ {
		pos := (h + i) & s.mask
		e := &s.slots[pos]
		switch e.state {
		case stateEmpty:
			if hasFree {
				return s.insertAt(freePos, key, offset, generation), false
			}
			return s.insertAt(pos, key, offset, generation), false
		case stateOccupied:
			if e.key == key {
				if e.offset == offset && e.generation == generation {
					return false, false
				}
				e.offset = offset
				e.generation = generation
				return false, true
			}
		case stateTombstone:
			if !hasFree {
				freePos = pos
				hasFree = true
			}
		}
	}
	if hasFree {
		return s.insertAt(freePos, key, offset, generation), false
	}
	return false, false
}

func (s *shard) insertAt(pos uint64, key [32]byte, offset uint64, generation uint32) bool {
	e := &s.slots[pos]
	e.key = key
	e.offset = offset
	e.generation = generation
	e.state = stateOccupied
	s.count++
	return true
}

// maybeGrow doubles the table when the load factor is too high. Caller holds s.mu.
func (s *shard) maybeGrow() {
	if float64(s.count)/float64(len(s.slots)) <= maxLoad {
		return
	}
	old := s.slots
	slots := make([]entry, len(old)*2)
	newMask := uint64(len(slots) - 1)
	var count uint64
	for i := range old {
		e := &old[i]
		if e.state != stateOccupied {
			continue
		}
		h := fnv64(e.key) & newMask
		var j uint64
		for j = 0; j <= newMask; j++ {
			pos := (h + j) & newMask
			ne := &slots[pos]
			if ne.state == stateEmpty {
				*ne = *e
				count++
				break
			}
		}
	}
	s.slots = slots
	s.mask = newMask
	s.count = count
}

// Delete removes key. It returns false if the key was not present.
func (idx *Index) Delete(key [32]byte) bool {
	s := &idx.shards[fnv64(key)%idx.nshards]
	s.mu.Lock()
	removed := s.delete(key)
	s.mu.Unlock()
	return removed
}

func (s *shard) delete(key [32]byte) bool {
	pos, found := s.find(key)
	if !found {
		return false
	}
	e := &s.slots[pos]
	e.state = stateTombstone
	s.count--
	return true
}

// Stats returns index statistics.
type Stats struct {
	Entries       uint64
	Slots         uint64
	BytesPerEntry uint64
}

// Stats reports current index statistics.
func (idx *Index) Stats() Stats {
	var total, slots uint64
	for i := range idx.shards {
		s := &idx.shards[i]
		s.mu.Lock()
		total += s.count
		slots += uint64(len(s.slots))
		s.mu.Unlock()
	}
	return Stats{
		Entries:       total,
		Slots:         slots,
		BytesPerEntry: 48, // size of entry{}; contains no pointers
	}
}

func nextPow2(v uint64) uint64 {
	v--
	v |= v >> 1
	v |= v >> 2
	v |= v >> 4
	v |= v >> 8
	v |= v >> 16
	v |= v >> 32
	v++
	return v
}
