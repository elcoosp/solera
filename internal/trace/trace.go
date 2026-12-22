// Package trace generates deterministic access traces from a seed.
//
// Traces are used to drive the Solera cache evaluation. Three workload shapes
// are supported: Zipf, sliding window with sparse far lookups, and
// multi-session agent with long idle periods. All generation is driven by a
// seeded PRNG so that the same seed always yields the same trace.
package trace

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
)

// Hint is the client tag that sets a block's initial heat bucket.
type Hint uint8

const (
	// HintLocal tags a block as actively reused; it starts in a hot bucket.
	HintLocal Hint = iota
	// HintSparseIndex tags a block touched rarely but unpredictably.
	HintSparseIndex
	// HintCold tags a block unlikely to be accessed again soon.
	HintCold
)

// Op is the type of a trace event.
type Op uint8

const (
	// OpGet reads a block, pinning it in DRAM.
	OpGet Op = iota
	// OpPut writes a block into the cache.
	OpPut
	// OpDelete removes a block from the cache.
	OpDelete
)

// Event is a single cache access.
type Event struct {
	Op   Op
	Key  [32]byte
	Size uint32
	Hint Hint
}

// Generator produces traces deterministically from a seed.
type Generator struct {
	rng *rand.Rand
}

// New returns a Generator seeded with seed. The same seed always produces the
// same sequence of events.
func New(seed uint64) *Generator {
	return &Generator{rng: rand.New(rand.NewPCG(seed, 0x9e3779b97f4a7c15))}
}

// keyBytes fills b with the little-endian encoding of v, left-padded to 32 bytes.
func keyBytes(v uint64) [32]byte {
	var k [32]byte
	binary.LittleEndian.PutUint64(k[:], v)
	return k
}

// sizeClass returns one of the supported block size classes (16, 64, 256 KiB).
func (g *Generator) sizeClass() uint32 {
	switch g.rng.Uint32N(3) {
	case 0:
		return 16 << 10
	case 1:
		return 64 << 10
	default:
		return 256 << 10
	}
}

// Zipf generates n events with keys drawn from a Zipf distribution over a
// keyspace of keyspace distinct keys. A small fraction of keys are hot and
// tagged HintLocal; the rest are HintCold. Sizes are drawn from the size
// classes.
func (g *Generator) Zipf(n, keyspace int) []Event {
	if n <= 0 || keyspace <= 0 {
		return nil
	}
	events := make([]Event, 0, n)
	cdf := zipfCDF(keyspace, 1.2)
	hot := keyspace / 10
	if hot < 1 {
		hot = 1
	}
	for i := 0; i < n; i++ {
		r := g.rng.Float64()
		rank := 1 + sortSearchFloat(cdf, r)
		if rank > keyspace {
			rank = keyspace
		}
		key := keyBytes(uint64(rank - 1))
		op := OpPut
		if g.rng.Uint32N(4) != 0 {
			op = OpGet
		}
		hint := HintCold
		if rank <= hot {
			hint = HintLocal
		}
		events = append(events, Event{
			Op:   op,
			Key:  key,
			Size: g.sizeClass(),
			Hint: hint,
		})
	}
	return events
}

// zipfCDF returns the cumulative distribution function for a Zipf distribution
// over ranks 1..n with exponent s.
func zipfCDF(n int, s float64) []float64 {
	var h float64
	for i := 1; i <= n; i++ {
		h += 1.0 / math.Pow(float64(i), s)
	}
	cdf := make([]float64, n)
	var acc float64
	for i := 1; i <= n; i++ {
		acc += (1.0 / math.Pow(float64(i), s)) / h
		cdf[i-1] = acc
	}
	return cdf
}

// sortSearchFloat returns the smallest index i such that cdf[i] >= x, or len(cdf).
func sortSearchFloat(cdf []float64, x float64) int {
	lo, hi := 0, len(cdf)
	for lo < hi {
		mid := (lo + hi) / 2
		if cdf[mid] < x {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// SlidingWindow generates n events. Most accesses target a sliding window of
// recent keys tagged HintLocal; a fraction (sparseRate) are sparse far lookups
// outside the window tagged HintSparseIndex.
func (g *Generator) SlidingWindow(n, window int, sparseRate float64) []Event {
	if n <= 0 || window <= 0 {
		return nil
	}
	events := make([]Event, 0, n)
	nextKey := uint64(0)
	windowKeys := make([]uint64, 0, window)
	for i := 0; i < n; i++ {
		if g.rng.Float64() < sparseRate && len(windowKeys) > 0 {
			// Sparse far lookup: jump to a fresh key outside the window.
			key := keyBytes(nextKey)
			nextKey++
			events = append(events, Event{
				Op:   OpGet,
				Key:  key,
				Size: g.sizeClass(),
				Hint: HintSparseIndex,
			})
			continue
		}
		if len(windowKeys) == 0 {
			key := keyBytes(nextKey)
			nextKey++
			windowKeys = append(windowKeys, uint64(nextKey-1))
			events = append(events, Event{
				Op:   OpPut,
				Key:  key,
				Size: g.sizeClass(),
				Hint: HintLocal,
			})
			continue
		}
		// Reuse a key from the window.
		k := windowKeys[g.rng.Uint32N(uint32(len(windowKeys)))]
		op := OpGet
		if g.rng.Uint32N(10) == 0 {
			op = OpPut
		}
		events = append(events, Event{
			Op:   op,
			Key:  keyBytes(k),
			Size: g.sizeClass(),
			Hint: HintLocal,
		})
	}
	return events
}

// MultiSession generates n events split into sessions separated by idle gaps.
// Within a session keys are drawn from a Zipf distribution; between sessions
// the working set shifts.
func (g *Generator) MultiSession(n, sessions int) []Event {
	if n <= 0 || sessions <= 0 {
		return nil
	}
	events := make([]Event, 0, n)
	perSession := n / sessions
	if perSession < 1 {
		perSession = 1
	}
	base := uint64(0)
	for s := 0; s < sessions && len(events) < n; s++ {
		keyspace := 1000 + int(g.rng.Uint32N(9000))
		sub := g.zipfN(perSession, keyspace, base)
		base += uint64(keyspace)
		events = append(events, sub...)
		if len(events) >= n {
			break
		}
		// Idle gap between sessions: no events emitted; consumers model the
		// gap as idle time.
	}
	if len(events) > n {
		events = events[:n]
	}
	return events
}

func (g *Generator) zipfN(n, keyspace int, base uint64) []Event {
	events := make([]Event, 0, n)
	cdf := zipfCDF(keyspace, 1.2)
	hot := keyspace / 10
	if hot < 1 {
		hot = 1
	}
	for i := 0; i < n; i++ {
		r := g.rng.Float64()
		rank := 1 + sortSearchFloat(cdf, r)
		if rank > keyspace {
			rank = keyspace
		}
		key := keyBytes(base + uint64(rank-1))
		op := OpGet
		if g.rng.Uint32N(4) == 0 {
			op = OpPut
		}
		hint := HintCold
		if rank <= hot {
			hint = HintLocal
		}
		events = append(events, Event{
			Op:   op,
			Key:  key,
			Size: g.sizeClass(),
			Hint: hint,
		})
	}
	return events
}
