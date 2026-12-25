package mover

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/dlq"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestReplayTornTailQuarantined: a torn tail found at startup produces one DLQ
// entry while every valid record before it is still recovered.
func TestReplayTornTailQuarantined(t *testing.T) {
	mem := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(mem, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(4096, 16, 2), seg)
	ctx := context.Background()
	keyA := [32]byte{1}
	keyB := [32]byte{2}
	if err := m.Put(ctx, keyA, []byte("A")); err != nil {
		t.Fatalf("put A: %v", err)
	}
	if err := m.Put(ctx, keyB, []byte("B")); err != nil {
		t.Fatalf("put B: %v", err)
	}
	// Corrupt the last record's payload so replay stops there.
	raw := make([]byte, 1)
	recs := seg.Replay()
	if len(recs) != 2 {
		t.Fatalf("expected 2 records, got %d", len(recs))
	}
	last := recs[len(recs)-1]
	if _, err := mem.ReadAt(raw, last.Offset+segment.HeaderSize); err != nil {
		t.Fatalf("read payload byte: %v", err)
	}
	raw[0] ^= 0xFF
	if _, err := mem.WriteAt(raw, last.Offset+segment.HeaderSize); err != nil {
		t.Fatalf("corrupt: %v", err)
	}

	q, err := dlq.Open(filepath.Join(t.TempDir(), "dlq.jsonl"), 1<<20)
	if err != nil {
		t.Fatalf("dlq open: %v", err)
	}
	seg2, err := segment.Open(mem, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	m2, err := NewWithOptions(pool.New(4096, 16, 2), seg2, Options{
		DLQ: q,
		Now: func() time.Time { return time.Unix(55, 0) },
	})
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	entries, err := q.ReadAll()
	if err != nil {
		t.Fatalf("dlq read: %v", err)
	}
	if len(entries) != 1 || entries[0].Source != "replay" {
		t.Fatalf("expected one replay DLQ entry, got %+v", entries)
	}
	if _, err := m2.Get(ctx, keyA); err != nil {
		t.Fatalf("valid prefix record lost: %v", err)
	}
	if _, err := m2.Get(ctx, keyB); !errors.Is(err, ErrNotFound) {
		t.Fatalf("torn record should not be readable, got %v", err)
	}
}
