package trace

import (
	"testing"
)

// TestDeterministicBySeed is the S01 acceptance test: the same seed must
// always yield the identical trace for every workload shape.
func TestDeterministicBySeed(t *testing.T) {
	seed := uint64(0xdeadbeefcafebabe)
	shapes := []struct {
		name string
		gen  func(*Generator) []Event
	}{
		{"Zipf", func(g *Generator) []Event { return g.Zipf(1000, 10000) }},
		{"SlidingWindow", func(g *Generator) []Event { return g.SlidingWindow(1000, 64, 0.1) }},
		{"MultiSession", func(g *Generator) []Event { return g.MultiSession(1000, 8) }},
	}
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			a := New(seed)
			b := New(seed)
			ta := shape.gen(a)
			tb := shape.gen(b)
			if len(ta) != len(tb) {
				t.Fatalf("length mismatch: %d vs %d", len(ta), len(tb))
			}
			for i := range ta {
				if ta[i] != tb[i] {
					t.Fatalf("event %d mismatch: %+v vs %+v", i, ta[i], tb[i])
				}
			}
		})
	}
}

// TestDifferentSeedsDiffer ensures distinct seeds produce distinct traces.
func TestDifferentSeedsDiffer(t *testing.T) {
	a := New(1).Zipf(100, 1000)
	b := New(2).Zipf(100, 1000)
	same := true
	for i := range a {
		if a[i] != b[i] {
			same = false
			break
		}
	}
	if same {
		t.Fatal("different seeds produced identical traces")
	}
}

// TestEventCount honors the requested count for every shape.
func TestEventCount(t *testing.T) {
	g := New(42)
	if got := len(g.Zipf(500, 1000)); got != 500 {
		t.Fatalf("Zipf: got %d want 500", got)
	}
	if got := len(g.SlidingWindow(500, 16, 0.2)); got != 500 {
		t.Fatalf("SlidingWindow: got %d want 500", got)
	}
	if got := len(g.MultiSession(500, 4)); got != 500 {
		t.Fatalf("MultiSession: got %d want 500", got)
	}
}
