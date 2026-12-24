// Package eval simulates cache policies offline over traces, including
// Belady's optimal eviction, an LRU baseline, and the heat-bucket policy.
// It reports hit ratio, evictions, and write amplification per capacity.
package eval

import (
	"bytes"
	"container/list"
	"sort"

	"github.com/elcoosp/solera/internal/trace"
)

// Stats is the result of simulating one policy over one trace.
type Stats struct {
	Policy    string  `json:"policy"`
	Capacity  int     `json:"capacity"` // blocks
	Hits      uint64  `json:"hits"`
	Misses    uint64  `json:"misses"`
	HitRatio  float64 `json:"hit_ratio"`
	Evictions uint64  `json:"evictions"`
	Inserts   uint64  `json:"inserts"`
	WriteAmp  float64 `json:"write_amp"` // writes / unique keys
}

// Policy is a cache eviction policy for simulation.
type Policy interface {
	Access(key [32]byte) bool
	Put(key [32]byte) bool
	Evict() [32]byte
	Delete(key [32]byte)
	Stats() Stats
}

// Sim runs policy p over events with the given capacity (in blocks).
func Sim(p Policy, events []trace.Event, _ int) Stats {
	for _, e := range events {
		switch e.Op {
		case trace.OpGet:
			p.Access(e.Key)
		case trace.OpPut:
			p.Put(e.Key)
		case trace.OpDelete:
			p.Delete(e.Key)
		}
	}
	return p.Stats()
}

// ---------- Belady optimal (offline) ----------

type belady struct {
	events      []trace.Event
	nextUse     []int
	pos         map[[32]byte]int
	accessLists map[[32]byte][]int
	inCache     map[[32]byte]bool
	capacity    int
	stats       Stats
	cur         int
}

func newBelady(events []trace.Event, capacity int) *belady {
	b := &belady{
		events:      events,
		capacity:    capacity,
		inCache:     make(map[[32]byte]bool),
		accessLists: make(map[[32]byte][]int),
		nextUse:     make([]int, len(events)),
	}
	for i, e := range events {
		if e.Op == trace.OpGet || e.Op == trace.OpPut {
			b.accessLists[e.Key] = append(b.accessLists[e.Key], i)
		}
	}
	b.pos = make(map[[32]byte]int, len(b.accessLists))
	for i, e := range events {
		if e.Op == trace.OpGet || e.Op == trace.OpPut {
			lst := b.accessLists[e.Key]
			pi := b.pos[e.Key]
			for pi < len(lst) && lst[pi] <= i {
				pi++
			}
			b.pos[e.Key] = pi
			if pi < len(lst) {
				b.nextUse[i] = lst[pi]
			} else {
				b.nextUse[i] = -1
			}
		} else {
			b.nextUse[i] = -1
		}
	}
	return b
}

func (b *belady) Access(key [32]byte) bool {
	cur := b.cur
	b.cur++
	if b.inCache[key] {
		b.stats.Hits++
		return true
	}
	b.stats.Misses++
	b.admitAt(key, cur)
	return false
}

func (b *belady) Put(key [32]byte) bool {
	cur := b.cur
	b.cur++
	if b.inCache[key] {
		return true
	}
	b.stats.Misses++
	b.admitAt(key, cur)
	return false
}

func (b *belady) admitAt(key [32]byte, cur int) {
	b.stats.Inserts++
	if len(b.inCache) < b.capacity {
		b.inCache[key] = true
		return
	}
	if b.capacity == 0 {
		return
	}
	victim := b.evictBeladyAt(cur)
	if victim != [32]byte{} {
		delete(b.inCache, victim)
		b.stats.Evictions++
	}
	b.inCache[key] = true
}

func (b *belady) evictBeladyAt(cur int) [32]byte {
	var victim [32]byte
	best := -1
	found := false
	for k := range b.inCache {
		nu := b.nextUseAfter(k, cur)
		if nu == -1 {
			nu = 1 << 30 // never used again: furthest possible
		}
		// Ties break on the smallest key so eviction never depends on map
		// iteration order (I5).
		if !found || nu > best || (nu == best && bytes.Compare(k[:], victim[:]) < 0) {
			best = nu
			victim = k
			found = true
		}
	}
	return victim
}

func (b *belady) nextUseAfter(key [32]byte, cur int) int {
	lst, ok := b.accessLists[key]
	if !ok {
		return -1
	}
	pi := sort.Search(len(lst), func(i int) bool { return lst[i] > cur })
	if pi < len(lst) {
		return lst[pi]
	}
	return -1
}

func (b *belady) Delete(key [32]byte) { delete(b.inCache, key) }

func (b *belady) Evict() [32]byte {
	return b.evictBeladyAt(b.cur)
}

func (b *belady) Stats() Stats {
	s := b.stats
	if total := s.Hits + s.Misses; total > 0 {
		s.HitRatio = float64(s.Hits) / float64(total)
	}
	if unique := s.Inserts; unique > 0 {
		s.WriteAmp = float64(s.Inserts+s.Evictions) / float64(unique)
	}
	s.Policy = "belady"
	s.Capacity = b.capacity
	return s
}

// ---------- LRU baseline ----------

type lru struct {
	order    *list.List
	items    map[[32]byte]*list.Element
	inCache  map[[32]byte]bool
	capacity int
	stats    Stats
}

func newLRU(capacity int) *lru {
	return &lru{
		items:    make(map[[32]byte]*list.Element),
		inCache:  make(map[[32]byte]bool),
		order:    list.New(),
		capacity: capacity,
	}
}

func (l *lru) Access(key [32]byte) bool {
	if l.inCache[key] {
		l.stats.Hits++
		l.order.MoveToFront(l.items[key])
		return true
	}
	l.stats.Misses++
	l.admit(key)
	return false
}

func (l *lru) Put(key [32]byte) bool {
	if l.inCache[key] {
		l.order.MoveToFront(l.items[key])
		return true
	}
	l.stats.Misses++
	l.admit(key)
	return false
}

func (l *lru) admit(key [32]byte) {
	l.stats.Inserts++
	if len(l.inCache) < l.capacity {
		l.inCache[key] = true
		e := l.order.PushFront(key)
		l.items[key] = e
		return
	}
	if l.capacity == 0 {
		return
	}
	last := l.order.Back()
	l.order.Remove(last)
	if k, ok := last.Value.([32]byte); ok {
		delete(l.items, k)
		delete(l.inCache, k)
	}
	l.stats.Evictions++
	l.inCache[key] = true
	e := l.order.PushFront(key)
	l.items[key] = e
}

func (l *lru) Delete(key [32]byte) {
	if !l.inCache[key] {
		return
	}
	delete(l.inCache, key)
	l.order.Remove(l.items[key])
	delete(l.items, key)
}

func (l *lru) Evict() [32]byte {
	if l.order.Len() == 0 {
		return [32]byte{}
	}
	last := l.order.Back()
	l.order.Remove(last)
	if k, ok := last.Value.([32]byte); ok {
		delete(l.items, k)
		delete(l.inCache, k)
		return k
	}
	return [32]byte{}
}

func (l *lru) Stats() Stats {
	s := l.stats
	if total := s.Hits + s.Misses; total > 0 {
		s.HitRatio = float64(s.Hits) / float64(total)
	}
	if unique := s.Inserts; unique > 0 {
		s.WriteAmp = float64(s.Inserts+s.Evictions) / float64(unique)
	}
	s.Policy = "lru"
	s.Capacity = l.capacity
	return s
}

// ---------- heat-bucket approximation ----------

type heat struct {
	buckets  []map[[32]byte]struct{}
	keyBkt   map[[32]byte]int
	inCache  map[[32]byte]bool
	capacity int
	nbuckets int
	stats    Stats
}

func newHeat(capacity, nbuckets int) *heat {
	h := &heat{
		buckets:  make([]map[[32]byte]struct{}, nbuckets),
		keyBkt:   make(map[[32]byte]int),
		inCache:  make(map[[32]byte]bool),
		capacity: capacity,
		nbuckets: nbuckets,
	}
	for i := range h.buckets {
		h.buckets[i] = make(map[[32]byte]struct{})
	}
	return h
}

func (h *heat) Access(key [32]byte) bool {
	if h.inCache[key] {
		h.stats.Hits++
		h.touchHotter(key)
		return true
	}
	h.stats.Misses++
	h.admit(key)
	return false
}

func (h *heat) Put(key [32]byte) bool {
	if h.inCache[key] {
		return true
	}
	h.stats.Misses++
	h.admit(key)
	return false
}

func (h *heat) touchHotter(key [32]byte) {
	b := h.keyBkt[key]
	if b > 0 {
		delete(h.buckets[b], key)
		h.buckets[b-1][key] = struct{}{}
		h.keyBkt[key] = b - 1
	}
}

func (h *heat) admit(key [32]byte) {
	h.stats.Inserts++
	if len(h.inCache) < h.capacity {
		h.inCache[key] = true
		b := h.nbuckets - 1
		h.buckets[b][key] = struct{}{}
		h.keyBkt[key] = b
		return
	}
	if h.capacity == 0 {
		return
	}
	victim := h.evictHeat()
	if victim != [32]byte{} {
		delete(h.inCache, victim)
		b := h.keyBkt[victim]
		delete(h.buckets[b], victim)
		delete(h.keyBkt, victim)
		h.stats.Evictions++
	}
	h.inCache[key] = true
	b := h.nbuckets - 1
	h.buckets[b][key] = struct{}{}
	h.keyBkt[key] = b
}

func (h *heat) evictHeat() [32]byte {
	for b := h.nbuckets - 1; b >= 0; b-- {
		if len(h.buckets[b]) == 0 {
			continue
		}
		keys := make([][32]byte, 0, len(h.buckets[b]))
		for k := range h.buckets[b] {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			return bytes.Compare(keys[i][:], keys[j][:]) < 0
		})
		return keys[0]
	}
	return [32]byte{}
}

func (h *heat) Delete(key [32]byte) {
	if !h.inCache[key] {
		return
	}
	delete(h.inCache, key)
	b := h.keyBkt[key]
	delete(h.buckets[b], key)
	delete(h.keyBkt, key)
}

func (h *heat) Evict() [32]byte {
	return h.evictHeat()
}

func (h *heat) Stats() Stats {
	s := h.stats
	if total := s.Hits + s.Misses; total > 0 {
		s.HitRatio = float64(s.Hits) / float64(total)
	}
	if unique := s.Inserts; unique > 0 {
		s.WriteAmp = float64(s.Inserts+s.Evictions) / float64(unique)
	}
	s.Policy = "heat"
	s.Capacity = h.capacity
	return s
}

// ---------- harness ----------

// RunAll simulates belady, lru, and heat over events at each capacity.
func RunAll(events []trace.Event, capacities []int) []Stats {
	out := make([]Stats, 0, 3*len(capacities))
	for _, cap := range capacities {
		out = append(out, Sim(newBelady(events, cap), events, cap))
		out = append(out, Sim(newLRU(cap), events, cap))
		out = append(out, Sim(newHeat(cap, 8), events, cap))
	}
	return out
}

// WriteCSV appends Stats rows as CSV to w (header written once if empty).
func WriteCSV(stats []Stats, w *bytes.Buffer) {
	if w.Len() == 0 {
		w.WriteString("policy,capacity,hits,misses,hit_ratio,evictions,inserts,write_amp\n")
	}
	for _, s := range stats {
		w.WriteString(s.Policy + ",")
		w.WriteString(itoa(s.Capacity) + ",")
		w.WriteString(itoa64(s.Hits, 10) + ",")
		w.WriteString(itoa64(s.Misses, 10) + ",")
		w.WriteString(ftoa(s.HitRatio) + ",")
		w.WriteString(itoa64(s.Evictions, 10) + ",")
		w.WriteString(itoa64(s.Inserts, 10) + ",")
		w.WriteString(ftoa(s.WriteAmp) + "\n")
	}
}
