package policy

import (
	"testing"

	"github.com/elcoosp/solera/internal/trace"
)

// TestTouchHeatOrder: the coldest unpinned key is the demotion candidate;
// pinning it promotes the next-coldest unpinned key.
func TestTouchHeatOrder(t *testing.T) {
	p := New()
	hot := [32]byte{1}
	cold := [32]byte{2}
	p.Touch(hot, trace.HintLocal)
	p.Touch(cold, trace.HintCold)
	if got := p.DemoteCandidate(); got != cold {
		t.Fatalf("expected cold key %x, got %x", cold[:2], got[:2])
	}
	p.Pin(cold)
	if got := p.DemoteCandidate(); got != hot {
		t.Fatalf("expected hot key %x after pinning cold, got %x", hot[:2], got[:2])
	}
}

// TestPinnedNeverDemoted: a pinned key is never a demotion candidate.
func TestPinnedNeverDemoted(t *testing.T) {
	p := New()
	key := [32]byte{9}
	p.Touch(key, trace.HintLocal)
	p.Pin(key)
	if got := p.DemoteCandidate(); got != [32]byte{} {
		t.Fatalf("expected no candidate (pinned), got %x", got[:2])
	}
	p.Unpin(key)
	if got := p.DemoteCandidate(); got != key {
		t.Fatalf("expected %x after unpin, got %x", key[:2], got[:2])
	}
}

// TestDecayCools: repeated decay drifts keys to the coldest bucket.
func TestDecayCools(t *testing.T) {
	p := New()
	a := [32]byte{1}
	b := [32]byte{2}
	p.Touch(a, trace.HintLocal)
	p.Touch(b, trace.HintLocal)
	for i := 0; i < nbuckets; i++ {
		p.Decay()
	}
	got := p.DemoteCandidate()
	if got == [32]byte{} {
		t.Fatal("expected a candidate after decay")
	}
	p.Pin(a)
	p.Pin(b)
	if got := p.DemoteCandidate(); got != [32]byte{} {
		t.Fatalf("expected no candidate when all pinned, got %x", got[:2])
	}
}

// TestHintPlacement: hint sets initial bucket; coldest hint demoted first.
func TestHintPlacement(t *testing.T) {
	p := New()
	local := [32]byte{1}
	cold := [32]byte{2}
	sparse := [32]byte{3}
	p.Touch(local, trace.HintLocal)
	p.Touch(cold, trace.HintCold)
	p.Touch(sparse, trace.HintSparseIndex)
	if got := p.DemoteCandidate(); got != cold {
		t.Fatalf("expected cold-hint key %x first, got %x", cold[:2], got[:2])
	}
}

// TestLRU tracks access order and evicts the least recently used.
func TestLRU(t *testing.T) {
	l := NewLRU()
	a := [32]byte{1}
	b := [32]byte{2}
	c := [32]byte{3}
	l.Access(a)
	l.Access(b)
	l.Access(c)
	if got := l.Evict(); got != a {
		t.Fatalf("expected %x evicted first, got %x", a[:2], got[:2])
	}
	l.Access(a)
	if got := l.Evict(); got != b {
		t.Fatalf("expected %x evicted next, got %x", b[:2], got[:2])
	}
	if l.Len() != 2 {
		t.Fatalf("expected len 2, got %d", l.Len())
	}
}
