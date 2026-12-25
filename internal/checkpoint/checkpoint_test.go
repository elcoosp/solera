package checkpoint

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/elcoosp/solera/internal/soleraerr"
)

func sample() Checkpoint {
	r1 := Record{Key: [32]byte{1}, Flags: 0, Data: []byte("first")}
	copy(r1.Trace[:], "0123456789abcdef")
	r2 := Record{Key: [32]byte{2}, Flags: 1, Data: []byte("second")}
	return Checkpoint{LogOffset: 1234, Records: []Record{r1, r2}}
}

func TestWriteReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ckpt.bin")
	cp := sample()
	if err := Write(path, cp); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got.LogOffset != cp.LogOffset || len(got.Records) != len(cp.Records) {
		t.Fatalf("header mismatch: %+v", got)
	}
	for i := range cp.Records {
		if got.Records[i].Key != cp.Records[i].Key || !bytes.Equal(got.Records[i].Data, cp.Records[i].Data) ||
			got.Records[i].Flags != cp.Records[i].Flags || got.Records[i].Trace != cp.Records[i].Trace {
			t.Fatalf("record %d mismatch: %+v", i, got.Records[i])
		}
	}
	// No temp file is left behind by the atomic write.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "ckpt.bin" {
		t.Fatalf("unexpected files after atomic write: %v", entries)
	}
}

func TestCorruptCheckpointDetected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ckpt.bin")
	if err := Write(path, sample()); err != nil {
		t.Fatalf("write: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	raw[len(raw)-1] ^= 0xFF
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if _, err := Read(path); !errors.Is(err, soleraerr.ErrCheckpointCorrupt) {
		t.Fatalf("expected ErrCheckpointCorrupt, got %v", err)
	}
	// Truncation is also corruption.
	if err := os.WriteFile(path, raw[:10], 0o600); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if _, err := Read(path); !errors.Is(err, soleraerr.ErrCheckpointCorrupt) {
		t.Fatalf("expected ErrCheckpointCorrupt on truncation, got %v", err)
	}
}

func TestIncompatibleMajorVersionRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ckpt.bin")
	if err := Write(path, sample()); err != nil {
		t.Fatalf("write: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	raw[4] = 99 // major version
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Read(path); !errors.Is(err, soleraerr.ErrSchemaIncompatible) {
		t.Fatalf("expected ErrSchemaIncompatible, got %v", err)
	}
}

func TestPreviousCheckpointSurvivesCrashMidWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ckpt.bin")
	first := sample()
	if err := Write(path, first); err != nil {
		t.Fatalf("write first: %v", err)
	}
	// Simulate a crash that leaves a partial temp file behind.
	if err := os.WriteFile(filepath.Join(dir, ".checkpoint-partial.tmp"), []byte("partial"), 0o600); err != nil {
		t.Fatalf("temp: %v", err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatalf("previous checkpoint unreadable after crash: %v", err)
	}
	if got.LogOffset != first.LogOffset {
		t.Fatalf("checkpoint changed: %+v", got)
	}
}
