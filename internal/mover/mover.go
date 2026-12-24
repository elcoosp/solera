// Package mover coordinates the DRAM <-> NVMe state machine: demote (DRAM->
// NVMe) and promote (NVMe->DRAM). It preserves exactly one authoritative
// residency per live key and never moves a pinned block. A policy (heat
// buckets) selects demotion victims; inclusive mode keeps the DRAM copy on
// demote.
package mover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	oteltrace "go.opentelemetry.io/otel/trace"
	otelnoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/elcoosp/solera/internal/arena"
	"github.com/elcoosp/solera/internal/policy"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
	"github.com/elcoosp/solera/internal/trace"
)

var otelTracer oteltrace.Tracer = otelnoop.Tracer{} // replaced by SetTracerProvider
var tracingEnabled atomic.Bool

// SetTracerProvider configures the OpenTelemetry tracer provider. Call once at
// startup. If not called, the hot path skips span creation entirely (zero
// allocations); a no-op tracer is never invoked.
func SetTracerProvider(tp oteltrace.TracerProvider) {
	if tp == nil {
		tracingEnabled.Store(false)
		return
	}
	otelTracer = tp.Tracer("solera.mover")
	tracingEnabled.Store(true)
}

func startSpan(ctx context.Context, name string) (context.Context, oteltrace.Span, bool) {
	if !tracingEnabled.Load() {
		return ctx, nil, false
	}
	ctx, span := otelTracer.Start(ctx, name)
	return ctx, span, true
}

func endSpan(span oteltrace.Span, ok bool) {
	if ok {
		span.End()
	}
}

var (
	// ErrNotFound is returned when a key is not present in the cache.
	ErrNotFound = errors.New("solera: not found")
	// ErrBusy is returned when an operation is attempted on a pinned block.
	ErrBusy = errors.New("solera: block pinned")
	// ErrContention is returned when a promotion loses repeated races.
	ErrContention = errors.New("solera: repeated contention on promote")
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
//
// Locking: m.mu guards meta and dramTo. Policy methods are always called with
// m.mu held. Segment appends happen under m.mu so the log order matches the
// metadata order.
//
// Durability: every Put is write-ahead — the block is appended to the segment
// log and fsynced before Put returns, and the log record is the authoritative
// copy. DRAM residency is a cache of that record, so demotion only drops the
// DRAM copy: it never re-reads or re-appends the block. On startup New replays
// the log to rebuild metadata (every recovered key starts on NVMe).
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

// New creates a Mover and rebuilds its metadata by replaying the segment log.
// Torn tails are truncated by Replay.
func New(p *pool.Pool, seg *segment.Segment) *Mover {
	m := &Mover{
		pool:   p,
		seg:    seg,
		meta:   make(map[[32]byte]*blockMeta),
		dramTo: make(map[uint64][32]byte),
		stop:   make(chan struct{}),
	}
	if seg != nil {
		for _, rec := range seg.Replay() {
			if rec.Flags == segment.FlagTombstone {
				delete(m.meta, rec.Key)
				continue
			}
			m.meta[rec.Key] = &blockMeta{tier: ResNVME, nvme: rec.Offset, gen: 1, key: rec.Key}
		}
	}
	return m
}

// SetPolicy attaches a heat-bucket policy for victim selection.
func (m *Mover) SetPolicy(pol *policy.Policy) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pol = pol
}

// Get returns a handle to key's block, promoting it to DRAM if it lives on
// NVMe. The handle must be released with Release. The DRAM hit path performs
// zero allocations.
func (m *Mover) Get(ctx context.Context, key [32]byte) (arena.Handle, error) {
	ctx, span, traced := startSpan(ctx, "mover.Get")
	defer endSpan(span, traced)
	if err := ctx.Err(); err != nil {
		return arena.Handle{}, fmt.Errorf("solera: context error: %w", err)
	}
	for attempt := 0; attempt < maxPromoteAttempts; attempt++ {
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
			m.dramTo[b.dram.Offset] = key
			h := b.dram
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
		b = m.meta[key]
		if b == nil {
			m.mu.Unlock()
			_ = m.pool.FreeBlock(h)
			return arena.Handle{}, ErrNotFound
		}
		if b.gen != gen || b.nvme != nvmeOff || b.tier != ResNVME {
			// The block moved while we were reading; retry with fresh state.
			m.mu.Unlock()
			_ = m.pool.FreeBlock(h)
			continue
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
		m.mu.Unlock()
		return h, nil
	}
	return arena.Handle{}, ErrContention
}

const maxPromoteAttempts = 8

// Put stores data under key in DRAM. Re-putting a DRAM-resident key with
// identical bytes is a no-op; with different bytes it returns ErrExists.
// A key resident on NVMe is overwritten by appending a new record.
func (m *Mover) Put(ctx context.Context, key [32]byte, data []byte) error {
	ctx, span, traced := startSpan(ctx, "mover.Put")
	defer endSpan(span, traced)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	if uint32(len(data)) > m.pool.Size() {
		return pool.ErrTooBig
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.meta[key]
	if b != nil {
		if b.tier == ResDRAM || b.tier == ResBoth {
			d, err := m.pool.Data(b.dram)
			if err != nil {
				return fmt.Errorf("solera: pool data: %w", err)
			}
			if !bytesEqual(d[:len(data)], data) || !isZero(d[len(data):]) {
				return pool.ErrExists
			}
			return nil
		}
		off, err := m.appendLocked(key, data, segment.FlagData)
		if err != nil {
			return fmt.Errorf("solera: segment append: %w", err)
		}
		b.nvme = off
		b.gen++
		if m.pol != nil {
			m.pol.Touch(key, trace.HintLocal)
		}
		return nil
	}
	h, err := m.pool.AllocBlock()
	if err != nil {
		return fmt.Errorf("solera: alloc block: %w", err)
	}
	d, err := m.pool.Data(h)
	if err != nil {
		_ = m.pool.FreeBlock(h)
		return fmt.Errorf("solera: pool data: %w", err)
	}
	copy(d, data)
	// Write-ahead: the record is fsynced before the Put is acknowledged.
	off, err := m.appendLocked(key, data, segment.FlagData)
	if err != nil {
		_ = m.pool.FreeBlock(h)
		return fmt.Errorf("solera: segment append: %w", err)
	}
	if m.pol != nil {
		m.pol.Touch(key, trace.HintCold)
	}
	m.meta[key] = &blockMeta{tier: ResDRAM, dram: h, nvme: off, gen: 1, pins: 0, key: key}
	m.dramTo[h.Offset] = key
	return nil
}

// Release unpins the block referenced by h. The block becomes eligible for
// demotion only when the last pin is released.
func (m *Mover) Release(h arena.Handle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.dramTo[h.Offset]
	if !ok {
		return arena.ErrInvalid
	}
	b := m.meta[key]
	if b == nil || (b.tier != ResDRAM && b.tier != ResBoth) || b.dram.Offset != h.Offset || b.dram.Generation != h.Generation {
		return arena.ErrInvalid
	}
	if b.pins == 0 {
		return errors.New("solera: release of unpinned block")
	}
	b.pins--
	if b.pins == 0 {
		delete(m.dramTo, h.Offset)
	}
	if m.pol != nil {
		m.pol.Unpin(key)
	}
	return nil
}

// Delete removes key. It returns ErrBusy if the block is pinned.
func (m *Mover) Delete(ctx context.Context, key [32]byte) error {
	ctx, span, traced := startSpan(ctx, "mover.Delete")
	defer endSpan(span, traced)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.meta[key]
	if b == nil {
		return ErrNotFound
	}
	if b.pins > 0 {
		return ErrBusy
	}
	// Write-ahead tombstone so a deleted key is never resurrected by replay.
	if _, err := m.appendLocked(key, nil, segment.FlagTombstone); err != nil {
		return fmt.Errorf("solera: segment tombstone: %w", err)
	}
	if b.tier == ResDRAM || b.tier == ResBoth {
		_ = m.pool.FreeBlock(b.dram)
		delete(m.dramTo, b.dram.Offset)
	}
	if m.pol != nil {
		m.pol.Forget(key)
	}
	delete(m.meta, key)
	return nil
}

// pickVictimLocked selects an unpinned DRAM-resident block to demote. The
// policy candidate is preferred; otherwise the lowest key in byte order wins,
// so victim choice never depends on map iteration order. Caller holds m.mu.
func (m *Mover) pickVictimLocked() *blockMeta {
	if m.pol != nil {
		key := m.pol.DemoteCandidate()
		if key != ([32]byte{}) {
			if b := m.meta[key]; b != nil && b.tier == ResDRAM && b.pins == 0 {
				return b
			}
		}
	}
	var best *blockMeta
	for _, b := range m.meta {
		if b.tier != ResDRAM || b.pins != 0 {
			continue
		}
		if best == nil || bytes.Compare(b.key[:], best.key[:]) < 0 {
			best = b
		}
	}
	return best
}

// DemoteOne demotes a single eligible DRAM-resident, unpinned block to NVMe,
// using the attached policy to pick the victim. In inclusive mode the DRAM
// copy is retained (tier becomes ResBoth).
//
// The block's authoritative copy already lives in the segment log (written
// ahead by Put), so demotion only drops the DRAM copy under m.mu: it never
// reads arena memory outside the lock and never appends a duplicate record.
func (m *Mover) DemoteOne(ctx context.Context) error {
	ctx, span, traced := startSpan(ctx, "mover.DemoteOne")
	defer endSpan(span, traced)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("solera: context error: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	victim := m.pickVictimLocked()
	if victim == nil {
		return errors.New("solera: nothing to demote")
	}
	inclusive := m.pol != nil && m.pol.IsInclusive()
	if inclusive {
		victim.tier = ResBoth
	} else {
		victim.tier = ResNVME
		_ = m.pool.FreeBlock(victim.dram)
		delete(m.dramTo, victim.dram.Offset)
	}
	victim.gen++
	return nil
}

// appendLocked appends a record, compacting the log once if it is full.
// Caller holds m.mu.
func (m *Mover) appendLocked(key [32]byte, data []byte, flags segment.Flags) (int64, error) {
	off, err := m.seg.AppendRecord(key, data, flags)
	if err == nil {
		return off, nil
	}
	if !errors.Is(err, segment.ErrFull) {
		return 0, fmt.Errorf("solera: segment append: %w", err)
	}
	if cerr := m.compactLocked(); cerr != nil {
		return 0, fmt.Errorf("solera: log full and compaction failed: %w", cerr)
	}
	off, err = m.seg.AppendRecord(key, data, flags)
	if err != nil {
		return 0, fmt.Errorf("solera: segment append after compaction: %w", err)
	}
	return off, nil
}

// Compact rewrites the log with only the live keys in sorted order, dropping
// stale records and tombstones, and updates every key's log offset.
func (m *Mover) Compact() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.compactLocked()
}

// compactLocked is Compact with m.mu already held.
func (m *Mover) compactLocked() error {
	keys := make([][32]byte, 0, len(m.meta))
	for key := range m.meta {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return bytes.Compare(keys[i][:], keys[j][:]) < 0 })
	recs := make([]segment.RewriteRecord, 0, len(keys))
	for _, key := range keys {
		b := m.meta[key]
		r, err := m.seg.ReadRecord(b.nvme)
		if err != nil {
			return fmt.Errorf("solera: compact read %x: %w", key[:4], err)
		}
		recs = append(recs, segment.RewriteRecord{Key: key, Data: r.Data})
	}
	offs, err := m.seg.Rewrite(recs)
	if err != nil {
		return fmt.Errorf("solera: compact rewrite: %w", err)
	}
	for i, key := range keys {
		m.meta[key].nvme = offs[i]
	}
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

// Residency reports the current tier of key. It is a diagnostic helper.
func (m *Mover) Residency(key [32]byte) Residency {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b := m.meta[key]; b != nil {
		return b.tier
	}
	return ResFree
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
