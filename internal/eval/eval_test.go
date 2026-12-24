package eval

import (
	"bytes"
	"testing"

	"github.com/elcoosp/solera/internal/trace"
)

func TestBeladyOptimalNeverWorseThanLRU(t *testing.T) {
	g := trace.New(42)
	events := g.Zipf(2000, 500)
	caps := []int{10, 50, 100, 200}
	for _, cap := range caps {
		b := Sim(newBelady(events, cap), events, cap)
		l := Sim(newLRU(cap), events, cap)
		if b.HitRatio < l.HitRatio-1e-9 {
			t.Fatalf("cap=%d belady hit=%.4f < lru hit=%.4f", cap, b.HitRatio, l.HitRatio)
		}
	}
}

func TestHeatAdmitsAndEvicts(t *testing.T) {
	g := trace.New(7)
	events := g.SlidingWindow(500, 50, 0.2)
	s := Sim(newHeat(20, 8), events, 20)
	if s.Inserts == 0 {
		t.Fatal("heat: expected inserts")
	}
	if s.HitRatio < 0 || s.HitRatio > 1 {
		t.Fatalf("heat: bad hit ratio %f", s.HitRatio)
	}
}

func TestLRUPromoteOnHit(t *testing.T) {
	l := newLRU(3)
	if l.Access([32]byte{1}) {
		t.Fatal("first access should be miss")
	}
	if !l.Access([32]byte{1}) {
		t.Fatal("second access should be hit")
	}
	s := l.Stats()
	if s.Hits != 1 || s.Misses != 1 {
		t.Fatalf("expected 1 hit 1 miss, got %+v", s)
	}
}

func TestWriteCSVHeader(t *testing.T) {
	var w bytes.Buffer
	WriteCSV([]Stats{{Policy: "belady", Capacity: 10, Hits: 5, Misses: 5, HitRatio: 0.5}}, &w)
	if w.Len() == 0 || !bytes.Contains(w.Bytes(), []byte("policy,capacity")) {
		t.Fatal("expected CSV header")
	}
}
