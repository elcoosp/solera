// Package metrics collects and exposes Solera cache metrics: tier usage
// (DRAM/NVMe), fragmentation, and write amplification. It serves /metrics as
// JSON and mounts /debug/pprof. OpenTelemetry metrics are recorded alongside
// the JSON snapshot for observability backends.
package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/pprof"
	"sync"
	"sync/atomic"
	"time"

	"github.com/elcoosp/solera/internal/pool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

var otelMeter metric.Meter = noop.Meter{} // replaced by SetMeterProvider
var otelEnabled atomic.Bool               // true once a real MeterProvider is set
var stageLatency metric.Float64Histogram  // set by initInstruments

// OTel instruments (created lazily on first Collect).
var (
	dramTotalBlocks     metric.Int64Gauge
	dramAllocatedBlocks metric.Int64Gauge
	dramFreeBlocks      metric.Int64Gauge
	dramBytes           metric.Int64Gauge
	nvmeBytesGauge      metric.Int64Gauge
	writeAmplification  metric.Float64Gauge
	fragmentation       metric.Float64Gauge
	pinnedBlocks        metric.Int64Gauge
	instrumentsInit     sync.Once
	instrumentsErr      error
)

// SetMeterProvider configures the OpenTelemetry meter provider. Call once at
// startup. If not called, a no-op meter is used and no OTel metrics are
// exported.
func SetMeterProvider(mp metric.MeterProvider) {
	otelMeter = mp.Meter("solera")
	otelEnabled.Store(mp != nil)
	instrumentsInit = sync.Once{} // reset so instruments are created on next Collect
	instrumentsErr = nil
}

// ObserveStage records the latency of one pipeline stage (put, get, demote,
// promote, replay) on the OTel histogram. It is a no-op until a MeterProvider
// is configured, so the hot path stays allocation-free by default.
func ObserveStage(ctx context.Context, stage string, d time.Duration) {
	if !otelEnabled.Load() || stageLatency == nil {
		return
	}
	stageLatency.Record(ctx, d.Seconds()*1000,
		metric.WithAttributes(attribute.String("stage", stage)))
}

// initInstruments creates OTel instruments on first Collect.
func initInstruments() {
	dramTotalBlocks, instrumentsErr = otelMeter.Int64Gauge("solera_dram_total_blocks",
		metric.WithDescription("Total DRAM blocks"),
		metric.WithUnit("{block}"))
	if instrumentsErr != nil {
		return
	}
	dramAllocatedBlocks, instrumentsErr = otelMeter.Int64Gauge("solera_dram_allocated_blocks",
		metric.WithDescription("Allocated DRAM blocks"),
		metric.WithUnit("{block}"))
	if instrumentsErr != nil {
		return
	}
	dramFreeBlocks, instrumentsErr = otelMeter.Int64Gauge("solera_dram_free_blocks",
		metric.WithDescription("Free DRAM blocks"),
		metric.WithUnit("{block}"))
	if instrumentsErr != nil {
		return
	}
	dramBytes, instrumentsErr = otelMeter.Int64Gauge("solera_dram_bytes",
		metric.WithDescription("DRAM bytes in use"),
		metric.WithUnit("By"))
	if instrumentsErr != nil {
		return
	}
	nvmeBytesGauge, instrumentsErr = otelMeter.Int64Gauge("solera_nvme_bytes",
		metric.WithDescription("NVMe bytes"),
		metric.WithUnit("By"))
	if instrumentsErr != nil {
		return
	}
	writeAmplification, instrumentsErr = otelMeter.Float64Gauge("solera_write_amplification",
		metric.WithDescription("GC write amplification"),
		metric.WithUnit("1"))
	if instrumentsErr != nil {
		return
	}
	fragmentation, instrumentsErr = otelMeter.Float64Gauge("solera_fragmentation",
		metric.WithDescription("DRAM fragmentation ratio"),
		metric.WithUnit("1"))
	if instrumentsErr != nil {
		return
	}
	pinnedBlocks, instrumentsErr = otelMeter.Int64Gauge("solera_pinned_blocks",
		metric.WithDescription("Pinned DRAM blocks"),
		metric.WithUnit("{block}"))
	if instrumentsErr != nil {
		return
	}
	stageLatency, instrumentsErr = otelMeter.Float64Histogram("solera_stage_latency_ms",
		metric.WithDescription("Per-stage pipeline latency in milliseconds"),
		metric.WithUnit("ms"))
}

// Metrics is a point-in-time snapshot of the cache.
type Metrics struct {
	Timestamp           string  `json:"timestamp"`
	DRAMTotalBlocks     uint32  `json:"dram_total_blocks"`
	DRAMAllocatedBlocks uint32  `json:"dram_allocated_blocks"`
	DRAMFreeBlocks      uint32  `json:"dram_free_blocks"`
	DRAMBytes           uint64  `json:"dram_bytes"`
	NVMEBytes           uint64  `json:"nvme_bytes"`
	WriteAmplification  float64 `json:"write_amplification"`
	Fragmentation       float64 `json:"fragmentation"`
	PinnedBlocks        uint32  `json:"pinned_blocks"`
	BackpressureEvents  uint64  `json:"backpressure_events"`
	DLQRecords          uint64  `json:"dlq_records"`
}

// Collector gathers metrics from the pool and an NVME byte-size provider.
type Collector struct {
	mu           sync.Mutex
	pool         *pool.Pool
	blockSize    uint32
	nvmeBytes    func() int64
	lastWA       float64
	backpressure func() uint64
	dlq          func() uint64
}

// New creates a Collector that samples metrics from the pool and an NVMe
// byte-size provider.
func New(p *pool.Pool, nvmeBytes func() int64) *Collector {
	return &Collector{pool: p, blockSize: p.Size(), nvmeBytes: nvmeBytes}
}

// SetCounters attaches monotonic counters for backpressure events and DLQ
// records so they appear in the metrics snapshot and Prometheus output.
func (c *Collector) SetCounters(backpressure, dlq func() uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.backpressure = backpressure
	c.dlq = dlq
}

// Collect samples current metrics.
func (c *Collector) Collect(ctx context.Context) Metrics {
	instrumentsInit.Do(initInstruments)

	c.mu.Lock()
	st := c.pool.Stats()
	free := st.Blocks - st.Allocated
	util := float64(0)
	if st.Blocks > 0 {
		util = float64(st.Allocated) / float64(st.Blocks)
	}
	wa := c.lastWA
	bpFn := c.backpressure
	dlqFn := c.dlq
	c.mu.Unlock()
	var bpCount, dlqCount uint64
	if bpFn != nil {
		bpCount = bpFn()
	}
	if dlqFn != nil {
		dlqCount = dlqFn()
	}

	var nvmeVal uint64
	if c.nvmeBytes != nil {
		nvmeVal = uint64(c.nvmeBytes())
	}

	m := Metrics{
		Timestamp:           time.Now().UTC().Format(time.RFC3339Nano),
		DRAMTotalBlocks:     st.Blocks,
		DRAMAllocatedBlocks: st.Allocated,
		DRAMFreeBlocks:      free,
		DRAMBytes:           uint64(st.Allocated) * uint64(c.blockSize),
		NVMEBytes:           nvmeVal,
		WriteAmplification:  wa,
		Fragmentation:       1.0 - util,
		PinnedBlocks:        st.Pinned,
		BackpressureEvents:  bpCount,
		DLQRecords:          dlqCount,
	}

	// Record OTel metrics (best-effort; no-op if instruments failed to create).
	if instrumentsErr == nil {
		dramTotalBlocks.Record(ctx, int64(m.DRAMTotalBlocks))
		dramAllocatedBlocks.Record(ctx, int64(m.DRAMAllocatedBlocks))
		dramFreeBlocks.Record(ctx, int64(m.DRAMFreeBlocks))
		dramBytes.Record(ctx, int64(m.DRAMBytes))
		nvmeBytesGauge.Record(ctx, int64(m.NVMEBytes))
		writeAmplification.Record(ctx, m.WriteAmplification)
		fragmentation.Record(ctx, m.Fragmentation)
		pinnedBlocks.Record(ctx, int64(m.PinnedBlocks))
	}

	return m
}

// SetWriteAmplification records the most recent GC write amplification.
func (c *Collector) SetWriteAmplification(wa float64) {
	c.mu.Lock()
	c.lastWA = wa
	c.mu.Unlock()
}

// WriteJSON encodes m as JSON to w.
func (m Metrics) WriteJSON(w io.Writer) error {
	if err := json.NewEncoder(w).Encode(m); err != nil {
		return fmt.Errorf("solera: encode metrics: %w", err)
	}
	return nil
}

// WritePrometheus encodes m in Prometheus text exposition format to w.
func (m Metrics) WritePrometheus(w io.Writer) error {
	writeGauge := func(name, help, unit string, v float64) error {
		if unit != "" {
			if _, err := fmt.Fprintf(w, "# HELP %s %s (%s)\n", name, help, unit); err != nil {
				return fmt.Errorf("solera: prometheus help %s: %w", name, err)
			}
		} else {
			if _, err := fmt.Fprintf(w, "# HELP %s %s\n", name, help); err != nil {
				return fmt.Errorf("solera: prometheus help %s: %w", name, err)
			}
		}
		if _, err := fmt.Fprintf(w, "# TYPE %s gauge\n", name); err != nil {
			return fmt.Errorf("solera: prometheus type %s: %w", name, err)
		}
		if _, err := fmt.Fprintf(w, "%s %g\n", name, v); err != nil {
			return fmt.Errorf("solera: prometheus gauge %s: %w", name, err)
		}
		return nil
	}
	if err := writeGauge("solera_dram_total_blocks", "Total DRAM blocks", "{block}", float64(m.DRAMTotalBlocks)); err != nil {
		return err
	}
	if err := writeGauge("solera_dram_allocated_blocks", "Allocated DRAM blocks", "{block}", float64(m.DRAMAllocatedBlocks)); err != nil {
		return err
	}
	if err := writeGauge("solera_dram_free_blocks", "Free DRAM blocks", "{block}", float64(m.DRAMFreeBlocks)); err != nil {
		return err
	}
	if err := writeGauge("solera_dram_bytes", "DRAM bytes in use", "By", float64(m.DRAMBytes)); err != nil {
		return err
	}
	if err := writeGauge("solera_nvme_bytes", "NVMe bytes", "By", float64(m.NVMEBytes)); err != nil {
		return err
	}
	if err := writeGauge("solera_write_amplification", "GC write amplification", "1", m.WriteAmplification); err != nil {
		return err
	}
	if err := writeGauge("solera_fragmentation", "DRAM fragmentation ratio", "1", m.Fragmentation); err != nil {
		return err
	}
	if err := writeGauge("solera_pinned_blocks", "Pinned DRAM blocks", "{block}", float64(m.PinnedBlocks)); err != nil {
		return err
	}
	if err := writeGauge("solera_backpressure_events", "Requests refused at a bounded limit", "1", float64(m.BackpressureEvents)); err != nil {
		return err
	}
	if err := writeGauge("solera_dlq_records", "Records quarantined in the dead-letter queue", "{record}", float64(m.DLQRecords)); err != nil {
		return err
	}
	return nil
}

// Handler returns an HTTP mux serving /metrics (JSON) and /debug/pprof.
func Handler(c *Collector) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = c.Collect(r.Context()).WriteJSON(w)
	})
	mux.HandleFunc("/metrics/prometheus", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_ = c.Collect(r.Context()).WritePrometheus(w)
	})
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	mux.Handle("/debug/pprof/block", pprof.Handler("block"))
	mux.Handle("/debug/pprof/mutex", pprof.Handler("mutex"))
	return mux
}
