// Package policy implements the demotion policy: heat buckets with decay,
// sparsity-aware hints, an LRU baseline, and an inclusive mode.
//
// The policy owns no blocks; it tracks key temperature and pin state and
// recommends demotion candidates. The mover applies the recommendation.
package policy

import (
	"container/list"
	"sync"

	"github.com/elcoosp/solera/internal/trace"
)

const nbuckets = 8

// Hint placement: local starts hottest, sparse-index mid, cold starts coldest.
func hintBucket(h trace.Hint) int {
	switch h {
	case trace.HintLocal:
		return 0
	case trace.HintSparseIndex:
		return nbuckets / 2
	case trace.HintCold:
		return nbuckets - 1
	}
	return nbuckets - 1
}

// Policy tracks key temperature across heat buckets and pin state.
type Policy struct {
	mu        sync.Mutex
	buckets   [nbuckets]*list.List // 0 = hottest
	keyElem   map[[32]byte]*list.Element
	keyBkt    map[[32]byte]int
	pinned    map[[32]byte]bool
	inclusive bool
}

// New builds a Policy.
func New() *Policy {
	p := &Policy{
		keyElem: make(map[[32]byte]*list.Element),
		keyBkt:  make(map[[32]byte]int),
		pinned:  make(map[[32]byte]bool),
	}
	for i := range p.buckets {
		p.buckets[i] = list.New()
	}
	return p
}

// Inclusive sets inclusive mode: demotions keep the DRAM copy (duplicate on
// NVMe) instead of moving.
func (p *Policy) Inclusive(inclusive bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inclusive = inclusive
}

// Touch records an access to key, moving it one bucket hotter. New keys are
// placed according to hint.
func (p *Policy) Touch(key [32]byte, hint trace.Hint) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if elem, ok := p.keyElem[key]; ok {
		b := p.keyBkt[key]
		if b > 0 {
			p.buckets[b].Remove(elem)
			p.buckets[b-1].PushFront(key)
			p.keyElem[key] = p.buckets[b-1].Front()
			p.keyBkt[key] = b - 1
		}
		return
	}
	b := hintBucket(hint)
	p.buckets[b].PushFront(key)
	p.keyElem[key] = p.buckets[b].Front()
	p.keyBkt[key] = b
}

// Pin marks key pinned; pinned keys are never demotion candidates.
func (p *Policy) Pin(key [32]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pinned[key] = true
}

// Unpin marks key unpinned.
func (p *Policy) Unpin(key [32]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.pinned, key)
}

// IsPinned reports whether key is pinned.
func (p *Policy) IsPinned(key [32]byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pinned[key]
}

// Decay shifts every key one bucket colder. Called periodically, not on the
// hot path.
func (p *Policy) Decay() {
	p.mu.Lock()
	defer p.mu.Unlock()
	type kv struct {
		key [32]byte
		b   int
	}
	var moved []kv
	for key := range p.keyElem {
		b := p.keyBkt[key]
		if b < nbuckets-1 {
			moved = append(moved, kv{key, b})
		}
	}
	for _, kv := range moved {
		p.buckets[kv.b].Remove(p.keyElem[kv.key])
		p.buckets[kv.b+1].PushFront(kv.key)
		p.keyElem[kv.key] = p.buckets[kv.b+1].Front()
		p.keyBkt[kv.key] = kv.b + 1
	}
}

// DemoteCandidate returns the best key to demote: an unpinned key from the
// coldest bucket, scanning warmer buckets if the coldest has only pinned keys.
// The zero key is returned when no candidate exists.
func (p *Policy) DemoteCandidate() [32]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	for b := nbuckets - 1; b >= 0; b-- {
		for e := p.buckets[b].Front(); e != nil; e = e.Next() {
			key, ok := e.Value.([32]byte)
			if !ok {
				continue
			}
			if !p.pinned[key] {
				return key
			}
		}
	}
	return [32]byte{}
}

// IsInclusive reports inclusive mode.
func (p *Policy) IsInclusive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inclusive
}

// Forget removes key from policy tracking (called on delete).
func (p *Policy) Forget(key [32]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.pinned, key)
	if e, ok := p.keyElem[key]; ok {
		p.buckets[p.keyBkt[key]].Remove(e)
		delete(p.keyElem, key)
		delete(p.keyBkt, key)
	}
}

// LRU is a simple least-recently-used baseline for comparison.
type LRU struct {
	mu    sync.Mutex
	items map[[32]byte]*list.Element
	order *list.List
}

// NewLRU builds an LRU.
func NewLRU() *LRU {
	return &LRU{items: make(map[[32]byte]*list.Element), order: list.New()}
}

// Access records an access to key (most-recently-used).
func (l *LRU) Access(key [32]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.items[key]; ok {
		l.order.MoveToFront(e)
		return
	}
	e := l.order.PushFront(key)
	l.items[key] = e
}

// Evict returns the least-recently-used key, or the zero key if empty.
func (l *LRU) Evict() [32]byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.order.Back(); e != nil {
		l.order.Remove(e)
		if k, ok := e.Value.([32]byte); ok {
			delete(l.items, k)
			return k
		}
	}
	return [32]byte{}
}

// Len returns the number of tracked keys.
func (l *LRU) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}
