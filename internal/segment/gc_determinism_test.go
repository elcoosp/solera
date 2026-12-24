package segment

import (
	"bytes"
	"testing"

	"github.com/elcoosp/solera/internal/device"
)

func gcCompactOrder(t *testing.T) []byte {
	t.Helper()
	c := NewCollector(1<<16, func() (device.Device, error) {
		return device.NewMemDevice(1 << 20), nil
	})
	const payload = 100
	for i := 0; i < 8; i++ {
		var k [32]byte
		k[0] = byte(i)
		if _, err := c.Append(k, bytes.Repeat([]byte{byte(i)}, payload)); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	if _, err := c.GC(); err != nil {
		t.Fatalf("gc: %v", err)
	}
	seg := c.segs[0]
	var out []byte
	for off := int64(0); off < seg.Size(); {
		var hdr [headerSize]byte
		if _, err := seg.dev.ReadAt(hdr[:], off); err != nil {
			t.Fatalf("read header: %v", err)
		}
		out = append(out, hdr[:32]...)
		off += int64(headerSize) + payload
	}
	return out
}

// TestGCOutputDeterministic is part of I5: compaction must lay live records out
// in a reproducible order. Filed red at SO-P0-01 (docs/AUDIT.md H08):
// Collector.GC iterates a map, so the compacted segment order changes run to
// run.
func TestGCOutputDeterministic(t *testing.T) {
	first := gcCompactOrder(t)
	for i := 0; i < 9; i++ {
		if got := gcCompactOrder(t); !bytes.Equal(first, got) {
			t.Fatalf("GC layout differs between identical runs (run %d)", i+2)
		}
	}
}
