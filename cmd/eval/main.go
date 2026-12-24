// Command eval runs Solera cache policy evaluation (Belady, LRU, heat) over
// generated traces and writes CSV results. One command rebuilds figures data.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/elcoosp/solera/internal/eval"
)

func main() {
	seed := flag.Uint64("seed", 42, "PRNG seed for trace generation")
	n := flag.Int("n", 10000, "number of trace events per workload")
	caps := flag.String("caps", "10,50,100,200,400", "comma-separated capacities (blocks)")
	out := flag.String("out", "eval_results.csv", "output CSV path")
	flag.Parse()

	capacities := parseCaps(*caps)
	workloads := eval.GenerateTraceWorkloads(*seed, *n)
	results := eval.RunWorkloads(workloads, capacities)

	if err := eval.WriteResultsCSV(results, *out); err != nil {
		fmt.Fprintln(os.Stderr, "eval:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s (%d results across %d workloads, %d capacities)\n", *out, len(results), len(workloads), len(capacities))
}

func parseCaps(s string) []int {
	var out []int
	for _, part := range splitComma(s) {
		var v int
		if _, err := fmt.Sscanf(part, "%d", &v); err != nil {
			continue
		}
		if v > 0 {
			out = append(out, v)
		}
	}
	return out
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}
