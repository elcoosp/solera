package mover

import (
	"context"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

func BenchmarkMoverPutGet(b *testing.B) {
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		b.Fatal(err)
	}
	p := pool.New(64<<10, 64, 4)
	m := New(p, seg)
	ctx := context.Background()

	key := [32]byte{1: 0x1}
	data := make([]byte, 64<<10)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := m.Put(ctx, key, data); err != nil {
			b.Fatal(err)
		}
		h, err := m.Get(ctx, key)
		if err != nil {
			b.Fatal(err)
		}
		if err := m.Release(h); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMoverDemotePromote(b *testing.B) {
	dev := device.NewMemDevice(1 << 22)
	seg, err := segment.Open(dev, 1<<22)
	if err != nil {
		b.Fatal(err)
	}
	p := pool.New(64<<10, 64, 4)
	m := New(p, seg)
	ctx := context.Background()

	key := [32]byte{1: 0x1}
	data := make([]byte, 64<<10)
	if err := m.Put(ctx, key, data); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := m.DemoteOne(ctx); err != nil {
			continue
		}
		h, err := m.Get(ctx, key)
		if err != nil {
			b.Fatal(err)
		}
		if err := m.Release(h); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPipelineThroughput measures end-to-end record processing: a warm
// DRAM Get + Release per iteration. Records/sec = 1e9 / ns/op and is recorded
// in bench/ledger.jsonl as a records_per_sec row for the claims gate.
func BenchmarkPipelineThroughput(b *testing.B) {
	dev := device.NewMemDevice(32 << 20)
	seg, err := segment.Open(dev, 32<<20)
	if err != nil {
		b.Fatal(err)
	}
	m := New(pool.New(4096, 512, 8), seg)
	ctx := context.Background()
	key := [32]byte{1}
	data := make([]byte, 4096)
	if err := m.Put(ctx, key, data); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h, err := m.Get(ctx, key)
		if err != nil {
			b.Fatal(err)
		}
		if err := m.Release(h); err != nil {
			b.Fatal(err)
		}
	}
}
