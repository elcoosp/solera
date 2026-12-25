// Package pool implements the DRAM-resident cache pool: Put/Get/Release/
// Delete over fixed-size slab blocks backed by a slab arena and a
// pointer-free sharded index.
//
// A Get pins the block in DRAM until Release; a pinned block is never moved or
// reused. A hit performs zero allocations.
package pool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/elcoosp/solera/internal/arena"
	"github.com/elcoosp/solera/internal/index"
	"github.com/elcoosp/solera/internal/soleraerr"
)

var (
	// ErrNotFound is returned when a key is not present in the pool.
	ErrNotFound = errors.New("solera: not found")
	// ErrBusy is returned when an operation is attempted on a pinned block.
	ErrBusy = errors.New("solera: block pinned")
	// ErrTooBig is returned when data exceeds the block size.
	ErrTooBig = errors.New("solera: data exceeds block size")
	// ErrExists is returned when re-putting a key with different bytes.
	ErrExists = errors.New("solera: key exists with different bytes")
)

// Key is a 32-byte cache key.
type Key [32]byte

// Handle references a pinned block in the DRAM arena.
type Handle = arena.Handle

// pinTracker counts pins per block using sharded slices (zero-allocation on
// the hit path).
type pinTracker struct {
	shards   []pinShard
	perShard uint64
}

type pinShard struct {
	mu     sync.Mutex
	counts []uint32
}

func newPinTracker(numBlocks, nshards int) *pinTracker {
	if nshards <= 0 {
		nshards = 1
	}
	perShard := (uint64(numBlocks) + uint64(nshards) - 1) / uint64(nshards)
	shards := make([]pinShard, nshards)
	for i := range shards {
		shards[i] = pinShard{counts: make([]uint32, perShard)}
	}
	return &pinTracker{shards: shards, perShard: perShard}
}

func (pt *pinTracker) shard(blockIdx uint64) (*pinShard, uint64) {
	s := blockIdx / pt.perShard
	return &pt.shards[s], blockIdx % pt.perShard
}

func (pt *pinTracker) inc(blockIdx uint64) {
	s, local := pt.shard(blockIdx)
	s.mu.Lock()
	s.counts[local]++
	s.mu.Unlock()
}

func (pt *pinTracker) dec(blockIdx uint64) error {
	s, local := pt.shard(blockIdx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counts[local] == 0 {
		return errors.New("solera: pin underflow")
	}
	s.counts[local]--
	return nil
}

// TotalPinned returns the number of blocks with a non-zero pin count.
func (pt *pinTracker) TotalPinned() uint32 {
	var total uint32
	for i := range pt.shards {
		s := &pt.shards[i]
		s.mu.Lock()
		for _, c := range s.counts {
			if c > 0 {
				total++
			}
		}
		s.mu.Unlock()
	}
	return total
}

func (pt *pinTracker) count(blockIdx uint64) uint32 {
	s, local := pt.shard(blockIdx)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[local]
}

// Pool holds the DRAM arena and the key index.
type Pool struct {
	mu        sync.Mutex // serializes Put/Delete to prevent races with Get pinning
	arena     *arena.Arena
	index     *index.Index
	pins      *pinTracker
	blockSize uint32
}

// New creates a Pool holding numBlocks blocks of blockSize bytes across nshards
// index/pin shards.
func New(blockSize uint32, numBlocks, nshards int) *Pool {
	ar := arena.NewArena(blockSize, numBlocks, nshards)
	ix := index.New(nshards, (numBlocks/nshards)+1)
	return &Pool{
		arena:     ar,
		index:     ix,
		pins:      newPinTracker(numBlocks, nshards),
		blockSize: blockSize,
	}
}

// Put stores data under key. data must be no larger than a block. Re-putting
// an existing key with different bytes returns ErrExists.
func (p *Pool) Put(ctx context.Context, k Key, data []byte) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	if uint32(len(data)) > p.blockSize {
		return ErrTooBig
	}
	p.mu.Lock()
	ik := [32]byte(k)
	off, gen, found := p.index.Get(ik)
	if found {
		h := arena.Handle{Offset: off, Length: p.blockSize, Generation: gen}
		existing, err := p.blockData(h)
		if err != nil {
			p.mu.Unlock()
			return err
		}
		if !bytes.Equal(existing[:len(data)], data) || !isZero(existing[len(data):]) {
			p.mu.Unlock()
			return ErrExists
		}
		p.mu.Unlock()
		return nil
	}
	h, err := p.arena.Alloc()
	if err != nil {
		p.mu.Unlock()
		if errors.Is(err, arena.ErrExhausted) {
			return fmt.Errorf("%w: %w", soleraerr.ErrBackpressure, fmt.Errorf("solera: arena alloc: %w", err))
		}
		return fmt.Errorf("solera: arena alloc: %w", err)
	}
	d, err := p.blockData(h)
	if err != nil {
		_ = p.arena.Free(h)
		p.mu.Unlock()
		return fmt.Errorf("solera: arena slice: %w", err)
	}
	copy(d, data)
	p.index.Put(ik, h.Offset, h.Generation)
	p.mu.Unlock()
	return nil
}

// Get pins the block for key in DRAM and returns its handle. The block must be
// released with Release. Returns ErrNotFound if the key is absent.
func (p *Pool) Get(ctx context.Context, k Key) (Handle, error) {
	if err := ctx.Err(); err != nil {
		return Handle{}, fmt.Errorf("solera: context error: %w", err)
	}
	p.mu.Lock()
	ik := [32]byte(k)
	off, gen, found := p.index.Get(ik)
	if !found {
		p.mu.Unlock()
		return Handle{}, ErrNotFound
	}
	h := arena.Handle{Offset: off, Length: p.blockSize, Generation: gen}
	p.pins.inc(off / uint64(p.blockSize))
	p.mu.Unlock()
	return h, nil
}

// Release unpins the block referenced by h.
func (p *Pool) Release(h Handle) error {
	return p.pins.dec(h.Offset / uint64(p.blockSize))
}

// Delete removes key from the pool. It returns ErrBusy if the block is pinned.
func (p *Pool) Delete(ctx context.Context, k Key) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	p.mu.Lock()
	ik := [32]byte(k)
	off, gen, found := p.index.Get(ik)
	if !found {
		p.mu.Unlock()
		return ErrNotFound
	}
	if p.pins.count(off/uint64(p.blockSize)) > 0 {
		p.mu.Unlock()
		return ErrBusy
	}
	h := arena.Handle{Offset: off, Length: p.blockSize, Generation: gen}
	if err := p.arena.Free(h); err != nil {
		p.mu.Unlock()
		return fmt.Errorf("solera: arena free: %w", err)
	}
	p.index.Delete(ik)
	p.mu.Unlock()
	return nil
}

// AllocBlock allocates a free arena block without writing data.
func (p *Pool) AllocBlock() (Handle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h, err := p.arena.Alloc()
	if err != nil {
		if errors.Is(err, arena.ErrExhausted) {
			return Handle{}, fmt.Errorf("%w: %w", soleraerr.ErrBackpressure, fmt.Errorf("solera: arena alloc: %w", err))
		}
		return Handle{}, fmt.Errorf("solera: arena alloc: %w", err)
	}
	return h, nil
}

// FreeBlock returns an arena block to the free list. The block must be
// unpinned.
func (p *Pool) FreeBlock(h Handle) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.arena.Free(h); err != nil {
		return fmt.Errorf("solera: arena free: %w", err)
	}
	return nil
}

// blockData returns a slice referencing the arena memory for h (no allocation).
func (p *Pool) blockData(h Handle) ([]byte, error) {
	d, err := p.arena.Slice(h)
	if err != nil {
		return nil, fmt.Errorf("solera: arena slice: %w", err)
	}
	return d, nil
}

// Data returns the byte slice for h (no allocation).
func (p *Pool) Data(h Handle) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, err := p.arena.Slice(h)
	if err != nil {
		return nil, fmt.Errorf("solera: arena slice: %w", err)
	}
	return d, nil
}

// Size returns the block size in bytes.
func (p *Pool) Size() uint32 {
	return p.blockSize
}

// Stats returns pool statistics.
type Stats struct {
	Blocks    uint32
	Allocated uint32
	Pinned    uint32
}

// Stats reports current pool statistics.
func (p *Pool) Stats() Stats {
	st := p.arena.Stats()
	return Stats{
		Blocks:    st.Blocks,
		Allocated: st.Allocated,
		Pinned:    p.pins.TotalPinned(),
	}
}

// isZero reports whether every byte of b is zero.
func isZero(b []byte) bool {
	for i := range b {
		if b[i] != 0 {
			return false
		}
	}
	return true
}
