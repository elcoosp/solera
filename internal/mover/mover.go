// Package mover coordinates the DRAM <-> NVMe state machine: demote (DRAM->
// NVMe) and promote (NVMe->DRAM). It preserves exactly one authoritative
// residency per live key and never moves a pinned block. A policy (heat
// buckets) selects demotion victims; inclusive mode keeps the DRAM copy on
// demote.
package mover

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/elcoosp/solera/internal/arena"
	"github.com/elcoosp/solera/internal/policy"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
	"github.com/elcoosp/solera/internal/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
	otelnoop "go.opentelemetry.io/otel/trace/noop"
)

var otelTracer oteltrace.Tracer = otelnoop.Tracer{} // replaced by SetTracerProvider

// SetTracerProvider configures the OpenTelemetry tracer provider. Call once at
// startup. If not called, a no-op tracer is used and no traces are exported.
func SetTracerProvider(tp oteltrace.TracerProvider) {
	otelTracer = tp.Tracer("solera.mover")
}

var (
	// ErrNotFound is returned when a key is not present in the cache.
	ErrNotFound = errors.New("solera: not found")
	// ErrBusy is returned when an operation is attempted on a pinned block.
	ErrBusy = errors.New("solera: block pinned")
)

// Residency describes where a block currently lives: DRAM, NVMe, both, or free.
type Residency uint8

const (
	// ResFree indicates the block is unallocated.
	ResFree Residency = iota
	// ResDRAM indicates the block lives in DRAM.
	ResDRAM
	// ResNVME indicates the block lives on NVMe.
	ResNVME
	// ResBoth indicates the block lives in both DRAM and NVMe (inclusive mode).
	ResBoth
)

type blockMeta struct {
	tier Residency
	pins uint32
	gen  uint32
	dram arena.Handle // valid when tier==ResDRAM or ResBoth
	nvme int64        // segment offset when tier==ResNVME or ResBoth
	key  [32]byte
}

// Mover coordinates demotion and promotion between the DRAM pool and the NVMe
// segment log.
type Mover struct {
	mu     sync.Mutex
	pool   *pool.Pool
	seg    *segment.Segment
	pol    *policy.Policy
	meta   map[[32]byte]*blockMeta
	dramTo map[uint64][32]byte // arena offset -> key

	stopOnce sync.Once
	stop     chan struct{}
}

// New creates a Mover that coordinates demotion and promotion between the DRAM
// pool and the NVMe segment log.
func New(p *pool.Pool, seg *segment.Segment) *Mover {
	return &Mover{
		pool:   p,
		seg:    seg,
		meta:   make(map[[32]byte]*blockMeta),
		dramTo: make(map[uint64][32]byte),
		stop:   make(chan struct{}),
	}
}

// SetPolicy attaches a heat-bucket policy for victim selection.
func (m *Mover) SetPolicy(pol *policy.Policy) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pol = pol
}

// Get returns a handle to key's block, promoting it to DRAM if it lives on
// NVMe. The handle must be released with Release.
func (m *Mover) Get(ctx context.Context, key [32]byte) (arena.Handle, error) {
	ctx, span := otelTracer.Start(ctx, "mover.Get")
	defer span.End()
	if err := ctx.Err(); err != nil {
		return arena.Handle{}, fmt.Errorf("solera: context error: %w", err)
	}
	m.mu.Lock()
	b := m.meta[key]
	if b == nil {
		m.mu.Unlock()
		return arena.Handle{}, ErrNotFound
	}
	if b.tier == ResDRAM || b.tier == ResBoth {
		if m.pol != nil {
			m.pol.Touch(key, trace.HintLocal)
			m.pol.Pin(key)
		}
		b.pins++
		h := b.dram
		m.dramTo[h.Offset] = key
		m.mu.Unlock()
		return h, nil
	}
	nvmeOff := b.nvme
	gen := b.gen
	m.mu.Unlock()

	h, err := m.pool.AllocBlock()
	if err != nil {
		return arena.Handle{}, fmt.Errorf("solera: alloc block: %w", err)
	}
	data, err := m.pool.Data(h)
	if err != nil {
		_ = m.pool.FreeBlock(h)
		return arena.Handle{}, fmt.Errorf("solera: pool data: %w", err)
	}
	_, src, err := m.seg.Read(nvmeOff, &key)
	if err != nil {
		_ = m.pool.FreeBlock(h)
		return arena.Handle{}, fmt.Errorf("solera: segment read: %w", err)
	}
	copy(data, src)

	m.mu.Lock()
	defer m.mu.Unlock()
	b = m.meta[key]
	if b == nil || (b.tier != ResNVME && b.tier != ResBoth) || b.gen != gen || b.nvme != nvmeOff {
		_ = m.pool.FreeBlock(h)
		return arena.Handle{}, ErrNotFound
	}
	if b.dram.Length != 0 {
		_ = m.pool.FreeBlock(b.dram)
	}
	if m.pol != nil {
		m.pol.Touch(key, trace.HintLocal)
		m.pol.Pin(key)
	}
	b.tier = ResDRAM
	b.dram = h
	b.gen++
	b.pins = 1
	m.dramTo[h.Offset] = key
	return h, nil
}

// Put stores data under key in DRAM. Re-putting a DRAM-resident key updates it
// in place. data must fit one block.
func (m *Mover) Put(ctx context.Context, key [32]byte, data []byte) error {
	ctx, span := otelTracer.Start(ctx, "mover.Put")
	defer span.End()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	if uint32(len(data)) > m.pool.Size() {
		return pool.ErrTooBig
	}
	m.mu.Lock()
	b := m.meta[key]
	if b != nil && (b.tier == ResDRAM || b.tier == ResBoth) {
		d, err := m.pool.Data(b.dram)
		if err != nil {
			m.mu.Unlock()
			return fmt.Errorf("solera: pool data: %w", err)
		}
		if uint32(len(data)) > m.pool.Size() {
			m.mu.Unlock()
			return pool.ErrTooBig
		}
		// Compare against full block: data must match the prefix, and any
		// bytes beyond len(data) in the block must be zero. Otherwise it is
		// a different block (stale bytes beyond a short write).
		if !bytesEqual(d[:len(data)], data) || !isZero(d[len(data):]) {
			m.mu.Unlock()
			return pool.ErrExists
		}
		// ResBoth: keep NVMe in sync by re-appending.
		if b.tier == ResBoth {
			off, err := m.seg.Append(key, data)
			if err != nil {
				m.mu.Unlock()
				return fmt.Errorf("solera: segment append: %w", err)
			}
			b = m.meta[key]
			if b == nil || b.tier != ResBoth {
				m.mu.Unlock()
				return ErrNotFound
			}
			b.nvme = off
			b.gen++
			if m.pol != nil {
				m.pol.Touch(key, trace.HintLocal)
			}
		}
		m.mu.Unlock()
		return nil
	}
	if b != nil && b.tier == ResNVME {
		off, err := m.seg.Append(key, data)
		m.mu.Unlock()
		if err != nil {
			return fmt.Errorf("solera: segment append: %w", err)
		}
		m.mu.Lock()
		b = m.meta[key]
		if b == nil || b.tier != ResNVME {
			m.mu.Unlock()
			return ErrNotFound
		}
		if m.pol != nil {
			m.pol.Touch(key, trace.HintLocal)
		}
		b.nvme = off
		b.gen++
		m.mu.Unlock()
		return nil
	}
	h, err := m.pool.AllocBlock()
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("solera: alloc block: %w", err)
	}
	d, err := m.pool.Data(h)
	if err != nil {
		_ = m.pool.FreeBlock(h)
		m.mu.Unlock()
		return fmt.Errorf("solera: pool data: %w", err)
	}
	copy(d, data)
	if m.pol != nil {
		m.pol.Touch(key, trace.HintCold)
	}
	m.meta[key] = &blockMeta{tier: ResDRAM, dram: h, gen: 1, pins: 0, key: key}
	m.dramTo[h.Offset] = key
	m.mu.Unlock()
	return nil
}

// Release unpins the block referenced by h.
func (m *Mover) Release(h arena.Handle) error {
	m.mu.Lock()
	key, ok := m.dramTo[h.Offset]
	if !ok {
		m.mu.Unlock()
		return arena.ErrInvalid
	}
	b := m.meta[key]
	if b == nil || (b.tier != ResDRAM && b.tier != ResBoth) || b.dram.Offset != h.Offset || b.dram.Generation != h.Generation {
		m.mu.Unlock()
		return arena.ErrInvalid
	}
	if b.pins == 0 {
		m.mu.Unlock()
		return errors.New("solera: release of unpinned block")
	}
	b.pins--
	if m.pol != nil {
		m.pol.Unpin(key)
	}
	delete(m.dramTo, h.Offset)
	m.mu.Unlock()
	return nil
}

// Delete removes key. It returns ErrBusy if the block is pinned.
func (m *Mover) Delete(ctx context.Context, key [32]byte) error {
	ctx, span := otelTracer.Start(ctx, "mover.Delete")
	defer span.End()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	m.mu.Lock()
	b := m.meta[key]
	if b == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	if b.pins > 0 {
		m.mu.Unlock()
		return ErrBusy
	}
	if b.tier == ResDRAM || b.tier == ResBoth {
		_ = m.pool.FreeBlock(b.dram)
		delete(m.dramTo, b.dram.Offset)
	}
	if m.pol != nil {
		m.pol.Forget(key)
	}
	delete(m.meta, key)
	m.mu.Unlock()
	return nil
}

// DemoteOne demotes a single eligible DRAM-resident, unpinned block to NVMe,
// using the attached policy to pick the victim. In inclusive mode the DRAM
// copy is retained (tier becomes ResBoth).
func (m *Mover) DemoteOne(ctx context.Context) error {
	ctx, span := otelTracer.Start(ctx, "mover.DemoteOne")
	defer span.End()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	m.mu.Lock()
	var victim *blockMeta
	if m.pol != nil {
		key := m.pol.DemoteCandidate()
		if key != [32]byte{} {
			victim = m.meta[key]
		}
	}
	if victim == nil || victim.tier != ResDRAM || victim.pins != 0 {
		// Fall back to scanning meta for any unpinned DRAM block.
		for _, b := range m.meta {
			if b.tier == ResDRAM && b.pins == 0 {
				victim = b
				break
			}
		}
	}
	if victim == nil {
		m.mu.Unlock()
		return errors.New("solera: nothing to demote")
	}
	key := victim.key
	h := victim.dram
	inclusive := m.pol != nil && m.pol.IsInclusive()
	// Read data while holding m.mu so the block cannot be freed or
	// reallocated between validation and the data read (TOCTOU guard).
	data, err := m.pool.Data(h)
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("solera: pool data: %w", err)
	}
	m.mu.Unlock()

	off, err := m.seg.Append(key, data)
	if err != nil {
		return fmt.Errorf("solera: segment append: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.meta[key]
	if b == nil || b.tier != ResDRAM || b.pins != 0 || b.dram != h {
		return nil
	}
	if inclusive {
		b.tier = ResBoth
		b.nvme = off
	} else {
		b.tier = ResNVME
		b.nvme = off
		_ = m.pool.FreeBlock(h)
		delete(m.dramTo, h.Offset)
	}
	b.gen++
	return nil
}

// Run performs background demotion until ctx is done or Stop is called.
func (m *Mover) Run(ctx context.Context) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("solera: context done: %w", ctx.Err())
		case <-m.stop:
			return nil
		case <-ticker.C:
			_ = m.DemoteOne(ctx)
		}
	}
}

// Stop halts the background demoter.
func (m *Mover) Stop() {
	m.stopOnce.Do(func() {
		close(m.stop)
	})
}

// Data returns the byte slice for a DRAM-resident handle (no allocation).
func (m *Mover) Data(h arena.Handle) ([]byte, error) {
	d, err := m.pool.Data(h)
	if err != nil {
		return nil, fmt.Errorf("solera: pool data: %w", err)
	}
	return d, nil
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

func isZero(b []byte) bool {
	for i := range b {
		if b[i] != 0 {
			return false
		}
	}
	return true
}
