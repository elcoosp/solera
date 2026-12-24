// Package arena implements a slab allocator over a single backing slice.
//
// Memory is carved into fixed-size blocks of a single size class, distributed
// across independent shards. Each shard owns a contiguous region and a free
// list, so allocation never overlaps a live block. Generations on handles make
// stale/double-free handles detectable.
//
// Invariant (verified by TestArenaNoOverlap and FuzzArena):
//   - every live handle's byte range is disjoint from every other live handle's;
//   - an allocated block is zeroed before it is handed out, so no stale bytes
//     from a previous allocation are ever visible;
//   - a handle is valid for exactly one Alloc/Free cycle; Free increments the
//     block generation so a stale handle is rejected.
//
// The backing store is a plain Go slice (v0.1 does not mmap). No unsafe code
// is used: Slice performs explicit bounds checks and Free validates offsets.
package arena

import (
	"errors"
	"sync"
)

var (
	// ErrExhausted is returned when every block is allocated.
	ErrExhausted = errors.New("solera: all blocks pinned")
	// ErrInvalid is returned for a handle that does not belong to this arena.
	ErrInvalid = errors.New("solera: invalid handle")
	// ErrDoubleFree is returned when freeing a handle already returned.
	ErrDoubleFree = errors.New("solera: double free")
)

// Handle references a block inside an Arena.
type Handle struct {
	Offset     uint64 // byte offset into the shared arena
	Length     uint32 // block size in bytes
	Generation uint32 // generation at allocation time; detects stale handles
}

// shard owns a contiguous slice of the arena and its own free list.
type shard struct {
	mu        sync.Mutex
	base      uint64
	blockSize uint32
	nblocks   uint32
	freeList  []uint32 // stack of free block indices
	gen       []uint32 // generation counter per block index
	next      uint32   // next block index to allocate from the bump region
	data      []byte   // this shard's slice of the arena backing store
}

// Arena is a pool of fixed-size blocks spread over shards.
type Arena struct {
	mu         sync.Mutex
	shards     []shard
	roundRobin uint32
	blockSize  uint32
	data       []byte // backing slab (single Go allocation, no pointers)
}

// NewArena builds an arena holding numBlocks blocks of blockSize bytes,
// spread across shards shards. The backing store is a single allocation.
func NewArena(blockSize uint32, numBlocks, shards int) *Arena {
	if shards <= 0 {
		shards = 1
	}
	if numBlocks <= 0 {
		numBlocks = 1
	}
	total := uint64(numBlocks) * uint64(blockSize)
	a := &Arena{
		blockSize: blockSize,
		shards:    make([]shard, shards),
		data:      make([]byte, total),
	}
	per := uint32(numBlocks) / uint32(shards)
	rem := uint32(numBlocks) % uint32(shards)
	base := uint64(0)
	for i := range a.shards {
		n := per
		if i < int(rem) {
			n++
		}
		a.shards[i] = shard{
			base:      base,
			blockSize: blockSize,
			nblocks:   n,
			freeList:  make([]uint32, 0, n),
			gen:       make([]uint32, n),
			next:      0,
			data:      a.data[base : base+uint64(n)*uint64(blockSize)],
		}
		base += uint64(n) * uint64(blockSize)
	}
	return a
}

// Slice returns the byte slice backing handle h, with bounds checking. It does
// not allocate.
func (a *Arena) Slice(h Handle) ([]byte, error) {
	if h.Length == 0 || h.Length > a.blockSize {
		return nil, ErrInvalid
	}
	if h.Offset+uint64(h.Length) > uint64(len(a.data)) {
		return nil, ErrInvalid
	}
	return a.data[h.Offset : h.Offset+uint64(h.Length)], nil
}

// Alloc returns a free block. It returns ErrExhausted when no block is free.
func (a *Arena) Alloc() (Handle, error) {
	a.mu.Lock()
	start := a.roundRobin
	a.roundRobin = (a.roundRobin + 1) % uint32(len(a.shards))
	a.mu.Unlock()

	shards := len(a.shards)
	for i := 0; i < shards; i++ {
		s := &a.shards[(start+uint32(i))%uint32(shards)]
		if h, err := s.alloc(); err == nil {
			return h, nil
		}
	}
	return Handle{}, ErrExhausted
}

// Free returns a block to the arena. The handle must have been handed out by
// Alloc and not yet freed.
func (a *Arena) Free(h Handle) error {
	if h.Length != a.blockSize {
		return ErrInvalid
	}
	for i := range a.shards {
		s := &a.shards[i]
		if h.Offset < s.base || h.Offset >= s.base+uint64(s.nblocks)*uint64(s.blockSize) {
			continue
		}
		return s.free(h)
	}
	return ErrInvalid
}

// Size returns the block size in bytes.
func (a *Arena) Size() uint32 {
	return a.blockSize
}

// Stats returns allocation statistics.
type Stats struct {
	Blocks    uint32
	Free      uint32
	Allocated uint32
}

// Stats returns per-arena statistics.
func (a *Arena) Stats() Stats {
	var st Stats
	for i := range a.shards {
		s := &a.shards[i]
		s.mu.Lock()
		st.Blocks += s.nblocks
		st.Free += uint32(len(s.freeList)) + (s.nblocks - s.next)
		s.mu.Unlock()
	}
	st.Allocated = st.Blocks - st.Free
	return st
}

func (s *shard) alloc() (Handle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var idx uint32
	if len(s.freeList) > 0 {
		last := len(s.freeList) - 1
		idx = s.freeList[last]
		s.freeList = s.freeList[:last]
	} else {
		if s.next >= s.nblocks {
			return Handle{}, ErrExhausted
		}
		idx = s.next
		s.next++
	}

	gen := s.gen[idx]
	s.gen[idx] = gen + 1
	offset := s.base + uint64(idx)*uint64(s.blockSize)
	// Zero the block so stale data from previous allocations is never visible.
	zeroBytes(s.data[uint64(idx)*uint64(s.blockSize) : uint64(idx+1)*uint64(s.blockSize)])
	return Handle{Offset: offset, Length: s.blockSize, Generation: gen}, nil
}

func (s *shard) free(h Handle) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := uint32((h.Offset - s.base) / uint64(s.blockSize))
	if idx >= s.nblocks {
		return ErrInvalid
	}
	// A live allocation has gen[idx] == Generation+1 (alloc bumped it once).
	if s.gen[idx] != h.Generation+1 {
		return ErrDoubleFree
	}
	s.gen[idx]++
	s.freeList = append(s.freeList, idx)
	return nil
}

// overlaps reports whether two same-sized handles cover common bytes.
func overlaps(a, b Handle) bool {
	return a.Offset < b.Offset+uint64(b.Length) && b.Offset < a.Offset+uint64(a.Length)
}

// zeroBytes sets every byte of b to zero.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
