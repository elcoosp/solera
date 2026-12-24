package eval

import (
	"os"
	"path/filepath"
	"testing"
)

// TestEvalReproducible is the H09 gate: the same seed must produce a
// byte-identical results CSV. Filed red at SO-P0-01 (docs/AUDIT.md H09):
// RunWorkloads iterates a map of workloads and the Belady eviction scan breaks
// ties by map iteration order, so two runs differ.
func TestEvalReproducible(t *testing.T) {
	caps := []int{10, 50}
	run := func() []byte {
		workloads := GenerateTraceWorkloads(42, 1000)
		results := RunWorkloads(workloads, caps)
		path := filepath.Join(t.TempDir(), "out.csv")
		if err := WriteResultsCSV(results, path); err != nil {
			t.Fatalf("write csv: %v", err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read csv: %v", err)
		}
		return b
	}
	first := run()
	for i := 0; i < 5; i++ {
		if got := run(); string(got) != string(first) {
			t.Fatalf("eval output differs between identical runs (run %d)", i+2)
		}
	}
}
