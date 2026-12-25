package mover

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
	"github.com/elcoosp/solera/internal/soleraerr"
)

// TestCheckpointRecoveryMatchesFullReplay: recovering from a checkpoint plus
// the log tail must yield the same live set, bytes, and trace IDs as replaying
// the whole log.
func TestCheckpointRecoveryMatchesFullReplay(t *testing.T) {
	ctx := context.Background()
	dev := device.NewMemDevice(4 << 20)
	seg, err := segment.Open(dev, 4<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(4096, 32, 4), seg)

	want := make(map[[32]byte][]byte)
	for i := 0; i < 10; i++ {
		var key [32]byte
		key[0] = byte(i + 1)
		data := bytes.Repeat([]byte{byte(i + 1)}, 50+i)
		if err := m.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		want[key] = data
	}
	if err := m.Delete(ctx, [32]byte{1}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	delete(want, [32]byte{1})

	ckptPath := filepath.Join(t.TempDir(), "ckpt.bin")
	if err := m.Checkpoint(ckptPath); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}

	// More changes after the checkpoint, including a delete of a checkpointed key.
	var key11 [32]byte
	key11[0] = 11
	if err := m.Put(ctx, key11, []byte("after-checkpoint")); err != nil {
		t.Fatalf("put after ckpt: %v", err)
	}
	want[key11] = []byte("after-checkpoint")
	if err := m.Delete(ctx, [32]byte{2}); err != nil {
		t.Fatalf("delete after ckpt: %v", err)
	}
	delete(want, [32]byte{2})

	recSeg, err := segment.Open(dev, 4<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	rec, err := NewWithCheckpoint(pool.New(4096, 32, 4), recSeg, ckptPath)
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	fullSeg, err := segment.Open(dev, 4<<20)
	if err != nil {
		t.Fatalf("reopen full: %v", err)
	}
	full := New(pool.New(4096, 32, 4), fullSeg)

	if len(rec.meta) != len(want) || len(full.meta) != len(want) {
		t.Fatalf("live set size: recovered=%d full=%d want=%d", len(rec.meta), len(full.meta), len(want))
	}
	for key, data := range want {
		h, err := rec.Get(ctx, key)
		if err != nil {
			t.Fatalf("recovered get: %v", err)
		}
		got, _ := rec.Data(h)
		_ = rec.Release(h)
		if !bytes.Equal(got[:len(data)], data) {
			t.Fatalf("recovered bytes mismatch for key %x", key[:4])
		}
		ht, err := full.Get(ctx, key)
		if err != nil {
			t.Fatalf("full get: %v", err)
		}
		_ = full.Release(ht)
		tr1, _ := rec.TraceID(key)
		tr2, _ := full.TraceID(key)
		if tr1 != tr2 {
			t.Fatalf("trace mismatch for key %x: %x vs %x", key[:4], tr1, tr2)
		}
	}
	if got := rec.Residency([32]byte{2}); got != ResFree {
		t.Fatalf("deleted-after-checkpoint key present: %v", got)
	}
}

func TestCheckpointMissingFallsBackToFullReplay(t *testing.T) {
	ctx := context.Background()
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	m := New(pool.New(4096, 16, 2), seg)
	if err := m.Put(ctx, [32]byte{5}, []byte("x")); err != nil {
		t.Fatalf("put: %v", err)
	}
	seg2, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	rec, err := NewWithCheckpoint(pool.New(4096, 16, 2), seg2, filepath.Join(t.TempDir(), "absent.bin"))
	if err != nil {
		t.Fatalf("recover without checkpoint: %v", err)
	}
	if _, err := rec.Get(ctx, [32]byte{5}); err != nil {
		t.Fatalf("key missing after fallback replay: %v", err)
	}
}

func TestCorruptCheckpointFailsRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.bin")
	if err := os.WriteFile(path, []byte("not a checkpoint"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	dev := device.NewMemDevice(1 << 20)
	seg, err := segment.Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_, err = NewWithCheckpoint(pool.New(4096, 16, 2), seg, path)
	if !errors.Is(err, soleraerr.ErrCheckpointCorrupt) {
		t.Fatalf("expected ErrCheckpointCorrupt, got %v", err)
	}
}
