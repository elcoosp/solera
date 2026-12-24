// Command loadgen measures mover Get latency with an open-loop schedule: each
// request has a fixed intended send time and latency is measured from that
// intended time to completion, so a stalled server does not silently drop
// samples from the tail (no coordinated omission).
//
// Modes:
//
//	dram  — warm DRAM hit (Get + Release)
//	nvme  — the key is demoted before each request, so Get promotes from NVMe
//	miss  — Get of an absent key (ErrNotFound)
//
// It prints p50/p99/p999 in nanoseconds and optionally appends Ledger rows
// (JSON lines) to the path given by -ledger.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

type ledgerRow struct {
	Commit    string  `json:"commit"`
	Go        string  `json:"go"`
	Hardware  string  `json:"hardware"`
	Cmd       string  `json:"cmd"`
	RawPath   string  `json:"raw_path"`
	Benchmark string  `json:"benchmark"`
	Metric    string  `json:"metric"`
	Value     float64 `json:"value"`
}

func main() {
	mode := flag.String("mode", "dram", "dram|nvme|miss")
	requests := flag.Int("n", 2000, "number of requests")
	rate := flag.Float64("rate", 2000, "requests per second")
	blockSize := flag.Uint("block-size", 64<<10, "block size")
	ledger := flag.String("ledger", "", "append ledger rows to this file")
	flag.Parse()

	stats, err := run(*mode, *requests, *rate, uint32(*blockSize))
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
	fmt.Printf("%s n=%d rate=%.0f/s p50=%dns p99=%dns p999=%dns max=%dns\n",
		stats.mode, *requests, *rate, stats.p50, stats.p99, stats.p999, stats.max)

	if *ledger != "" {
		if err := appendLedger(*ledger, stats); err != nil {
			fmt.Fprintln(os.Stderr, "loadgen:", err)
			os.Exit(1)
		}
	}
}

type percentiles struct {
	mode           string
	p50, p99, p999 int64
	max            int64
}

func run(mode string, requests int, rate float64, blockSize uint32) (percentiles, error) {
	dev := device.NewMemDevice(128 << 20)
	seg, err := segment.Open(dev, 128<<20)
	if err != nil {
		return percentiles{}, fmt.Errorf("open segment: %w", err)
	}
	m := mover.New(pool.New(blockSize, 256, 8), seg)
	ctx := context.Background()

	key := [32]byte{1}
	data := make([]byte, blockSize)
	if err := m.Put(ctx, key, data); err != nil {
		return percentiles{}, fmt.Errorf("put: %w", err)
	}
	// Promote once so the DRAM path is warm.
	h, err := m.Get(ctx, key)
	if err != nil {
		return percentiles{}, fmt.Errorf("warm get: %w", err)
	}
	if err := m.Release(h); err != nil {
		return percentiles{}, fmt.Errorf("warm release: %w", err)
	}
	if mode == "nvme" {
		if err := m.DemoteOne(ctx); err != nil {
			return percentiles{}, fmt.Errorf("demote: %w", err)
		}
	}

	missing := [32]byte{0xff}
	latencies := make([]int64, 0, requests)
	interval := time.Duration(float64(time.Second) / rate)
	start := time.Now()
	for i := 0; i < requests; i++ {
		intended := start.Add(time.Duration(i) * interval)
		if wait := time.Until(intended); wait > 0 {
			time.Sleep(wait)
		}
		var err error
		var got mover.Residency
		switch mode {
		case "dram":
			hh, gerr := m.Get(ctx, key)
			if gerr == nil {
				gerr = m.Release(hh)
			}
			err = gerr
		case "nvme":
			_ = m.DemoteOne(ctx)
			hh, gerr := m.Get(ctx, key)
			if gerr == nil {
				gerr = m.Release(hh)
			}
			err = gerr
			got = m.Residency(key)
		case "miss":
			if _, gerr := m.Get(ctx, missing); gerr == nil {
				err = errors.New("unexpected hit")
			}
		default:
			return percentiles{}, fmt.Errorf("unknown mode %q", mode)
		}
		_ = got
		if err != nil {
			return percentiles{}, fmt.Errorf("request %d: %w", i, err)
		}
		latencies = append(latencies, time.Since(intended).Nanoseconds())
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	return percentiles{
		mode: mode,
		p50:  at(latencies, 0.50),
		p99:  at(latencies, 0.99),
		p999: at(latencies, 0.999),
		max:  latencies[len(latencies)-1],
	}, nil
}

func at(sorted []int64, q float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(q*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func appendLedger(path string, p percentiles) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open ledger: %w", err)
	}
	defer func() { _ = f.Close() }()

	commit, _ := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	enc := json.NewEncoder(f)
	bench := "Loadgen-" + p.mode + "-hit"
	if p.mode == "miss" {
		bench = "Loadgen-miss"
	}
	for _, m := range []struct {
		name string
		val  int64
	}{
		{"p50_ns", p.p50},
		{"p99_ns", p.p99},
		{"p999_ns", p.p999},
	} {
		row := ledgerRow{
			Commit:    strings.TrimSpace(string(commit)),
			Go:        runtime.Version(),
			Hardware:  hardware(),
			Cmd:       "go run ./cmd/loadgen -mode " + p.mode,
			RawPath:   "bench/raw/loadgen.txt",
			Benchmark: bench,
			Metric:    m.name,
			Value:     float64(m.val),
		}
		if err := enc.Encode(row); err != nil {
			return fmt.Errorf("encode ledger row: %w", err)
		}
	}
	return nil
}

func hardware() string {
	out, err := exec.Command("uname", "-srm").Output()
	if err != nil {
		return "unknown"
	}
	hw := strings.TrimSpace(string(out))
	if cpu, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output(); err == nil {
		if s := strings.TrimSpace(string(cpu)); s != "" {
			hw += " " + s
		}
	}
	return hw
}
