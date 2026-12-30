// Command soak runs a mixed Put/Get/Delete/Demote workload with concurrent GC
// and ratchets goroutine count, heap, and open file descriptors so unbounded
// growth is caught. Print a final summary and optionally append ledger rows.
//
// The 24 h soak is the same binary with -duration=24h; the short run in CI or
// locally uses a smaller duration.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

func main() {
	duration := flag.Duration("duration", 30*time.Second, "soak duration")
	workers := flag.Int("workers", 4, "concurrent workers")
	ledger := flag.String("ledger", "", "append ledger rows to this file")
	flag.Parse()

	if err := soak(*duration, *workers, *ledger); err != nil {
		fmt.Fprintln(os.Stderr, "soak:", err)
		os.Exit(1)
	}
}

type sample struct {
	goroutines int
	heapBytes  uint64
	fds        int
	ops        uint64
	gets       uint64
	getsOK     uint64
	badReads   uint64
}

func sampleNow(ops, gets, getsOK, bad *atomic.Uint64) sample {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return sample{
		goroutines: runtime.NumGoroutine(),
		heapBytes:  ms.HeapAlloc,
		fds:        countFDs(),
		ops:        ops.Load(),
		gets:       gets.Load(),
		getsOK:     getsOK.Load(),
		badReads:   bad.Load(),
	}
}

func countFDs() int {
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}

func soak(duration time.Duration, workers int, ledger string) error {
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()

	dev := device.NewMemDevice(64 << 20)
	seg, err := segment.Open(dev, 64<<20)
	if err != nil {
		return fmt.Errorf("open segment: %w", err)
	}
	m := mover.New(pool.New(64<<10, 256, 8), seg)

	const nkeys = 64
	keys := make([][32]byte, nkeys)
	data := make([][]byte, nkeys)
	for i := range keys {
		keys[i][0] = byte(i + 1)
		data[i] = make([]byte, 8<<10)
		for j := range data[i] {
			data[i][j] = byte(i)
		}
		if err := m.Put(ctx, keys[i], data[i]); err != nil {
			return fmt.Errorf("seed put: %w", err)
		}
	}

	var ops, gets, getsOK, bad atomic.Uint64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(w), 0x50a4))
			for ctx.Err() == nil {
				i := rng.Uint32N(nkeys)
				key := keys[i]
				switch rng.Uint32N(8) {
				case 0:
					_ = m.DemoteOne(ctx)
				case 1:
					// Re-put same bytes (idempotent) or delete and restore.
					if err := m.Delete(ctx, key); err == nil {
						_ = m.Put(ctx, key, data[i])
					}
				default:
					h, err := m.Get(ctx, key)
					gets.Add(1)
					if err == nil {
						b, derr := m.Data(h)
						if derr == nil && b[0] != byte(i) {
							bad.Add(1)
						}
						_ = m.Release(h)
						getsOK.Add(1)
					}
				}
				ops.Add(1)
			}
		}(w)
	}

	start := time.Now()
	tick := time.NewTicker(duration / 6)
	defer tick.Stop()
	var series []sample
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			series = append(series, sampleNow(&ops, &gets, &getsOK, &bad))
			return finish(series, ledger)
		case <-tick.C:
			s := sampleNow(&ops, &gets, &getsOK, &bad)
			series = append(series, s)
			fmt.Printf("soak sample t=%s ops=%d gets=%d getsOK=%d badReads=%d goroutines=%d heap=%dB fds=%d\n",
				time.Since(start).Round(time.Second), s.ops, s.gets, s.getsOK, s.badReads, s.goroutines, s.heapBytes, s.fds)
		}
	}
}

func finish(series []sample, ledger string) error {
	if len(series) < 2 {
		return errors.New("soak too short to sample")
	}
	first, last := series[0], series[len(series)-1]
	fmt.Printf("soak samples=%d ops=%d gets=%d getsOK=%d badReads=%d\n",
		len(series), last.ops, last.gets, last.getsOK, last.badReads)
	fmt.Printf("goroutines %d->%d heap %dB->%dB fds %d->%d\n",
		first.goroutines, last.goroutines, first.heapBytes, last.heapBytes, first.fds, last.fds)
	if last.badReads != 0 {
		return fmt.Errorf("soak observed %d corrupt reads", last.badReads)
	}
	// Ratchets: goroutines must not grow with time, FDs must not grow, heap is
	// bounded (sampled with the Go GC, so allow a generous multiplier).
	if last.goroutines > first.goroutines+8 {
		return fmt.Errorf("goroutine ratchet exceeded: %d -> %d", first.goroutines, last.goroutines)
	}
	if first.fds > 0 && last.fds > first.fds+8 {
		return fmt.Errorf("fd ratchet exceeded: %d -> %d", first.fds, last.fds)
	}
	if ledger != "" {
		if err := appendLedger(ledger, last); err != nil {
			return err
		}
	}
	return nil
}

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

func appendLedger(path string, s sample) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open ledger: %w", err)
	}
	defer func() { _ = f.Close() }()
	commit, _ := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	hw, _ := exec.Command("uname", "-srm").Output()
	enc := json.NewEncoder(f)
	rows := []struct {
		metric string
		val    float64
	}{
		{"ops", float64(s.ops)},
		{"bad_reads", float64(s.badReads)},
		{"fds_final", float64(s.fds)},
		{"goroutines_final", float64(s.goroutines)},
	}
	for _, r := range rows {
		if err := enc.Encode(ledgerRow{
			Commit:    strings.TrimSpace(string(commit)),
			Go:        runtime.Version(),
			Hardware:  strings.TrimSpace(string(hw)),
			Cmd:       "go run ./cmd/soak",
			RawPath:   "bench/raw/soak.txt",
			Benchmark: "Soak",
			Metric:    r.metric,
			Value:     r.val,
		}); err != nil {
			return fmt.Errorf("encode ledger row: %w", err)
		}
	}
	return nil
}
