package metrics

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/elcoosp/solera/internal/pool"
)

func TestCollect(t *testing.T) {
	p := pool.New(64<<10, 64, 4)
	c := New(p, nil)

	m := c.Collect(context.Background())
	if m.DRAMTotalBlocks != 64 {
		t.Fatalf("expected 64 total blocks, got %d", m.DRAMTotalBlocks)
	}
	if m.DRAMAllocatedBlocks != 0 {
		t.Fatalf("expected 0 allocated, got %d", m.DRAMAllocatedBlocks)
	}
	if m.Fragmentation != 1.0 {
		t.Fatalf("expected fragmentation 1.0 (empty), got %f", m.Fragmentation)
	}

	if _, err := p.AllocBlock(); err != nil {
		t.Fatal(err)
	}
	m = c.Collect(context.Background())
	if m.DRAMAllocatedBlocks != 1 {
		t.Fatalf("expected 1 allocated, got %d", m.DRAMAllocatedBlocks)
	}
	if m.DRAMBytes != uint64(64<<10) {
		t.Fatalf("expected 64KiB DRAM bytes, got %d", m.DRAMBytes)
	}
}

func TestWriteJSON(t *testing.T) {
	c := New(pool.New(16<<10, 4, 2), nil)
	m := c.Collect(context.Background())
	var buf bytes.Buffer
	if err := m.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var js map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &js); err != nil {
		t.Fatal(err)
	}
	if _, ok := js["dram_total_blocks"]; !ok {
		t.Fatal("missing dram_total_blocks")
	}
}
