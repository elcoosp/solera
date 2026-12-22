// Command figures reads an eval_results.csv and renders SVG figures:
// capacity vs hit ratio and capacity vs write amplification, per workload.
// One command rebuilds figures (paired with bench/rebuild.sh).
package main

import (
	"encoding/csv"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

type stat struct {
	workload string
	policy   string
	cap      int
	hitRatio float64
	writeAmp float64
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: figures <csv> [outdir]")
		os.Exit(2)
	}
	csvPath := os.Args[1]
	outDir := "figures"
	if len(os.Args) >= 3 {
		outDir = os.Args[2]
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "figures:", err)
		os.Exit(1)
	}

	stats, err := loadCSV(csvPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "figures:", err)
		os.Exit(1)
	}

	workloads := workloadList(stats)
	policies := policyList(stats)
	caps := capList(stats)

	for _, wl := range workloads {
		if err := writeChart(outDir, wl, "hit_ratio", stats, policies, caps,
			func(s stat) float64 { return s.hitRatio }, "Hit ratio vs capacity", "hit ratio"); err != nil {
			fmt.Fprintln(os.Stderr, "figures:", err)
			os.Exit(1)
		}
		if err := writeChart(outDir, wl, "write_amp", stats, policies, caps,
			func(s stat) float64 { return s.writeAmp }, "Write amplification vs capacity", "write amp"); err != nil {
			fmt.Fprintln(os.Stderr, "figures:", err)
			os.Exit(1)
		}
	}
	fmt.Printf("wrote %d figures to %s\n", len(workloads)*2, outDir)
}

func loadCSV(path string) ([]stat, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("solera: open csv %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	rd := csv.NewReader(f)
	rd.FieldsPerRecord = -1
	recs, err := rd.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("solera: read csv %s: %w", path, err)
	}
	if len(recs) < 2 {
		return nil, fmt.Errorf("empty csv: %s", path)
	}
	header := recs[0]
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.TrimSpace(h)] = i
	}
	need := []string{"workload", "policy", "capacity", "hit_ratio", "write_amp"}
	for _, n := range need {
		if _, ok := idx[n]; !ok {
			return nil, fmt.Errorf("missing column %q", n)
		}
	}
	var out []stat
	for _, r := range recs[1:] {
		if len(r) <= idx["write_amp"] {
			continue
		}
		capv, err := strconv.Atoi(strings.TrimSpace(r[idx["capacity"]]))
		if err != nil {
			continue
		}
		hr, err := strconv.ParseFloat(strings.TrimSpace(r[idx["hit_ratio"]]), 64)
		if err != nil {
			continue
		}
		wa, err := strconv.ParseFloat(strings.TrimSpace(r[idx["write_amp"]]), 64)
		if err != nil {
			continue
		}
		out = append(out, stat{
			workload: strings.TrimSpace(r[idx["workload"]]),
			policy:   strings.TrimSpace(r[idx["policy"]]),
			cap:      capv,
			hitRatio: hr,
			writeAmp: wa,
		})
	}
	return out, nil
}

func workloadList(stats []stat) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range stats {
		if !seen[s.workload] {
			seen[s.workload] = true
			out = append(out, s.workload)
		}
	}
	sort.Strings(out)
	return out
}

func policyList(stats []stat) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range stats {
		if !seen[s.policy] {
			seen[s.policy] = true
			out = append(out, s.policy)
		}
	}
	sort.Strings(out)
	return out
}

func capList(stats []stat) []int {
	seen := map[int]bool{}
	var out []int
	for _, s := range stats {
		if !seen[s.cap] {
			seen[s.cap] = true
			out = append(out, s.cap)
		}
	}
	sort.Ints(out)
	return out
}

func valueAt(stats []stat, wl, pol string, capacity int, pick func(stat) float64) (float64, bool) {
	for _, s := range stats {
		if s.workload == wl && s.policy == pol && s.cap == capacity {
			return pick(s), true
		}
	}
	return 0, false
}

func writeChart(outDir, wl, metric string, stats []stat, policies []string, caps []int,
	pick func(stat) float64, title, ylabel string) error {
	width, height := 640, 360
	margin := 50

	// Collect points per policy.
	type pt struct{ x, y float64 }
	series := map[string][]pt{}
	minY, maxY := math.MaxFloat64, -math.MaxFloat64
	for _, pol := range policies {
		var pts []pt
		for _, cap := range caps {
			v, ok := valueAt(stats, wl, pol, cap, pick)
			if !ok {
				continue
			}
			pts = append(pts, pt{x: float64(cap), y: v})
			if v < minY {
				minY = v
			}
			if v > maxY {
				maxY = v
			}
		}
		if len(pts) > 0 {
			series[pol] = pts
		}
	}
	if len(series) == 0 {
		return nil
	}
	if len(caps) == 0 {
		return nil
	}
	if minY == maxY {
		maxY = minY + 1
	}
	if minY < 0 {
		minY = 0
	}
	yPad := (maxY - minY) * 0.08
	minY -= yPad
	maxY += yPad

	var sb strings.Builder
	fmt.Fprintf(&sb, `<svg width="%d" height="%d" xmlns="http://www.w3.org/2000/svg">
  <rect width="100%%" height="100%%" fill="white"/>
  <text x="%d" y="%d" font-family="sans-serif" font-size="16" fill="#222" text-anchor="middle">%s</text>
`, width, height, width/2, 30, title)

	// Axes.
	axX := margin
	axY := height - margin
	plotWi := width - 2*margin
	plotHi := height - 2*margin - 24
	plotW := float64(plotWi)
	plotH := float64(plotHi)
	minXf := float64(caps[0])
	maxXf := float64(caps[len(caps)-1])
	xSpan := maxXf - minXf
	if xSpan == 0 {
		xSpan = 1
	}

	fmt.Fprintf(&sb, `  <line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#333" stroke-width="1.5"/>
  <line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#333" stroke-width="1.5"/>
`, axX, axY, axX+plotWi, axY, axX, axY, axX, axY-plotHi)

	// X axis labels.
	for _, cap := range caps {
		x := float64(axX) + (float64(cap)-minXf)/xSpan*plotW
		fmt.Fprintf(&sb, `  <text x="%.1f" y="%d" font-family="sans-serif" font-size="11" fill="#333" text-anchor="middle">%d</text>
`, x, axY+18, cap)
	}
	// Y axis labels.
	ny := 5
	for i := 0; i <= ny; i++ {
		y := minY + float64(i)/float64(ny)*(maxY-minY)
		py := float64(axY) - (y-minY)/(maxY-minY)*plotH
		fmt.Fprintf(&sb, `  <text x="%d" y="%.1f" font-family="sans-serif" font-size="11" fill="#333" text-anchor="end">%.2f</text>
`, axX-6, py+4, y)
	}
	fmt.Fprintf(&sb, `  <text x="%d" y="%d" font-family="sans-serif" font-size="13" fill="#222" text-anchor="middle">capacity (blocks)</text>
`, width/2, height-6)
	fmt.Fprintf(&sb, `  <text x="%d" y="%d" font-family="sans-serif" font-size="13" fill="#222" transform="rotate(-90 %d,%d)" text-anchor="middle">%s</text>
`, 16, height/2, 16, height/2, ylabel)

	colors := map[string]string{
		"belady": "#1f77b4",
		"lru":    "#ff7f0e",
		"heat":   "#2ca02c",
	}
	colorI := 0
	fallback := []string{"#d62728", "#9467bd", "#8c564b", "#e377c2"}
	for _, pol := range policies {
		pts, ok := series[pol]
		if !ok || len(pts) < 2 {
			continue
		}
		color, ok := colors[pol]
		if !ok {
			color = fallback[colorI%len(fallback)]
			colorI++
		}
		var path strings.Builder
		for i, p := range pts {
			px := float64(axX) + (p.x-minXf)/(maxXf-minXf)*plotW
			py := float64(axY) - (p.y-minY)/(maxY-minY)*plotH
			if i == 0 {
				fmt.Fprintf(&path, "M %.1f,%.1f", px, py)
			} else {
				fmt.Fprintf(&path, " L %.1f,%.1f", px, py)
			}
		}
		fmt.Fprintf(&sb, `  <path d="%s" stroke="%s" stroke-width="2" fill="none"/>
`, path.String(), color)
		// Legend dot + label.
		lx := width - 140
		ly := 50 + colorI*18
		fmt.Fprintf(&sb, `  <rect x="%d" y="%d" width="12" height="12" fill="%s"/>
  <text x="%d" y="%d" font-family="sans-serif" font-size="12" fill="#222">%s</text>
`, lx, ly-10, color, lx+16, ly+4, pol)
	}

	sb.WriteString(`</svg>
`)
	name := strings.Join([]string{wl, metric, "svg"}, ".")
	path := outDir + "/" + name
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		return fmt.Errorf("solera: write figure %s: %w", path, err)
	}
	return nil
}
