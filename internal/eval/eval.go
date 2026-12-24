// Package eval provides the evaluation harness: running policies across
// capacities and workloads, writing CSV, and generating figures.
package eval

import (
	"bytes"
	"fmt"
	"os"
	"sort"

	"github.com/elcoosp/solera/internal/trace"
)

// Result is a named Stats with the workload label.
type Result struct {
	Workload string
	Stats
}

// RunWorkloads runs all policies over all workloads at all capacities.
func RunWorkloads(workloads map[string][]trace.Event, capacities []int) []Result {
	names := make([]string, 0, len(workloads))
	for wl := range workloads {
		names = append(names, wl)
	}
	sort.Strings(names)
	out := make([]Result, 0, len(names)*len(capacities)*3)
	for _, wl := range names {
		for _, s := range RunAll(workloads[wl], capacities) {
			out = append(out, Result{Workload: wl, Stats: s})
		}
	}
	return out
}

// WriteResultsCSV writes all results as CSV to path.
func WriteResultsCSV(results []Result, path string) error {
	var w bytes.Buffer
	w.WriteString("workload,policy,capacity,hits,misses,hit_ratio,evictions,inserts,write_amp\n")
	for _, r := range results {
		w.WriteString(r.Workload + ",")
		writeStatsCSV(r.Stats, &w)
	}
	if err := os.WriteFile(path, w.Bytes(), 0o644); err != nil {
		return fmt.Errorf("solera: write eval results %s: %w", path, err)
	}
	return nil
}

func writeStatsCSV(s Stats, w *bytes.Buffer) {
	w.WriteString(s.Policy + ",")
	w.WriteString(itoa(s.Capacity) + ",")
	w.WriteString(itoa64(s.Hits, 10) + ",")
	w.WriteString(itoa64(s.Misses, 10) + ",")
	w.WriteString(ftoa(s.HitRatio) + ",")
	w.WriteString(itoa64(s.Evictions, 10) + ",")
	w.WriteString(itoa64(s.Inserts, 10) + ",")
	w.WriteString(ftoa(s.WriteAmp) + "\n")
}

// GenerateTraceWorkloads builds the standard evaluation workloads.
func GenerateTraceWorkloads(seed uint64, n int) map[string][]trace.Event {
	g := trace.New(seed)
	return map[string][]trace.Event{
		"zipf":      g.Zipf(n, 1000),
		"sliding":   g.SlidingWindow(n, 200, 0.1),
		"multisess": g.MultiSession(n, 5),
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	return string(b)
}

func itoa64(v uint64, base int) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%uint64(base))}, b...)
		v /= uint64(base)
	}
	return string(b)
}

func ftoa(v float64) string {
	if v == 0 {
		return "0"
	}
	return formatFloat(v, 4)
}

func formatFloat(v float64, prec int) string {
	neg := v < 0
	if neg {
		v = -v
	}
	mult := 1.0
	for i := 0; i < prec; i++ {
		mult *= 10
	}
	scaled := int64(v*mult + 0.5)
	intPart := scaled / int64(mult)
	fracPart := scaled % int64(mult)
	var b []byte
	if intPart == 0 {
		b = append(b, '0')
	} else {
		var tmp []byte
		for intPart > 0 {
			tmp = append([]byte{byte('0' + intPart%10)}, tmp...)
			intPart /= 10
		}
		b = append(b, tmp...)
	}
	b = append(b, '.')
	for i := prec - 1; i >= 0; i-- {
		d := (fracPart / int64(pow10(i))) % 10
		b = append(b, byte('0'+d))
	}
	// Trim trailing zeros.
	for len(b) > 0 && b[len(b)-1] == '0' && bytes.Contains(b, []byte{'.'}) {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] == '.' {
		b = b[:len(b)-1]
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

func pow10(n int) int64 {
	r := int64(1)
	for i := 0; i < n; i++ {
		r *= 10
	}
	return r
}
