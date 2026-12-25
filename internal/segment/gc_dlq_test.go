package segment

import (
	"errors"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/dlq"
	"github.com/elcoosp/solera/internal/soleraerr"
)

// TestGCQuarantinesUnreadableRecord: a live record whose payload was corrupted
// is moved to the DLQ instead of silently dropped or aborting compaction.
func TestGCQuarantinesUnreadableRecord(t *testing.T) {
	maxSeg := int64(64 << 10)
	c := NewCollector(maxSeg, func() (device.Device, error) {
		return device.NewMemDevice(int(maxSeg)), nil
	})
	q, err := dlq.Open(t.TempDir()+"/dlq.jsonl", 1<<20)
	if err != nil {
		t.Fatalf("dlq open: %v", err)
	}
	c.SetDLQ(q)
	c.now = func() time.Time { return time.Unix(100, 0) }

	keyA := [32]byte{1}
	keyB := [32]byte{2}
	offA, err := c.Append(keyA, []byte("payload-A"))
	if err != nil {
		t.Fatalf("append A: %v", err)
	}
	if _, err := c.Append(keyB, []byte("payload-B")); err != nil {
		t.Fatalf("append B: %v", err)
	}
	// Corrupt A's payload on the backing device.
	if _, err := c.segs[0].dev.WriteAt([]byte{0xff}, offA+headerSize); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if _, err := c.GC(); err != nil {
		t.Fatalf("gc: %v", err)
	}
	entries, err := q.ReadAll()
	if err != nil {
		t.Fatalf("dlq read: %v", err)
	}
	if len(entries) != 1 || entries[0].Source != "gc" {
		t.Fatalf("expected one quarantined entry, got %+v", entries)
	}
	got, err := c.Read(keyB)
	if err != nil || string(got) != "payload-B" {
		t.Fatalf("healthy key lost after GC: %q err=%v", got, err)
	}
	if _, err := c.Read(keyA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("corrupt key should be quarantined, got %v", err)
	}
}

// TestGCStopsWhenDLQFull: a full DLQ aborts compaction without dropping data.
func TestGCStopsWhenDLQFull(t *testing.T) {
	maxSeg := int64(64 << 10)
	c := NewCollector(maxSeg, func() (device.Device, error) {
		return device.NewMemDevice(int(maxSeg)), nil
	})
	q, err := dlq.Open(t.TempDir()+"/dlq.jsonl", 80)
	if err != nil {
		t.Fatalf("dlq open: %v", err)
	}
	c.SetDLQ(q)
	keyA := [32]byte{1}
	offA, err := c.Append(keyA, []byte("payload-A"))
	if err != nil {
		t.Fatalf("append A: %v", err)
	}
	if _, err := c.segs[0].dev.WriteAt([]byte{0xff}, offA+headerSize); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	_, err = c.GC()
	if !errors.Is(err, soleraerr.ErrDLQFull) {
		t.Fatalf("expected ErrDLQFull, got %v", err)
	}
	// The live map is unchanged: GC did not drop the key.
	if _, ok := c.live[keyA]; !ok {
		t.Fatal("key dropped from live map after failed quarantine")
	}
}
