package device

import (
	"errors"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// TestDirectSegmentFramingIsAligned checks that the segment log's framing can
// actually be written through the direct-I/O device: every chunk written must
// be a multiple of Align(). Filed red at SO-P0-01 (docs/AUDIT.md H04): the
// segment writes a 40-byte header, which the direct device rejects.
func TestDirectSegmentFramingIsAligned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "segment.log")
	d, err := Open(path, true)
	if err != nil {
		t.Fatalf("open direct: %v", err)
	}
	defer func() { _ = d.Close() }()

	if _, err := d.WriteAt(make([]byte, 40), 0); err != nil {
		t.Fatalf("segment header write rejected by direct device (align=%d): %v", d.Align(), err)
	}
}

// TestDirectAlignPerOS pins the alignment the direct path advertises.
func TestDirectAlignPerOS(t *testing.T) {
	want := 4096
	if runtime.GOOS == "linux" {
		want = 512
	}
	if got := defaultAlign(); got != want {
		t.Fatalf("defaultAlign() = %d, want %d on %s", got, want, runtime.GOOS)
	}
}

// TestDirectUnalignedBounceRoundTrip: unaligned reads and writes through the
// direct device are served by the aligned bounce buffer and round-trip
// byte-identically.
func TestDirectUnalignedBounceRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bounce.log")
	d, err := Open(path, true)
	if err != nil {
		t.Fatalf("open direct: %v", err)
	}
	defer func() { _ = d.Close() }()

	payload := make([]byte, 5000)
	for i := range payload {
		payload[i] = byte(i * 7)
	}
	if n, err := d.WriteAt(payload, 37); err != nil || n != len(payload) {
		t.Fatalf("unaligned write: n=%d err=%v", n, err)
	}
	if err := d.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	got := make([]byte, len(payload))
	if n, err := d.ReadAt(got, 37); err != nil || n != len(got) {
		t.Fatalf("unaligned read: n=%d err=%v", n, err)
	}
	if string(got) != string(payload) {
		t.Fatal("bounce round-trip mismatch")
	}
	// A neighbouring aligned write must not clobber the bounced range.
	if _, err := d.WriteAt(make([]byte, 4096), 8192); err != nil {
		t.Fatalf("aligned write: %v", err)
	}
	again := make([]byte, len(payload))
	if _, err := d.ReadAt(again, 37); err != nil {
		t.Fatalf("re-read: %v", err)
	}
	if string(again) != string(payload) {
		t.Fatal("bounce data clobbered by neighbouring aligned write")
	}
}

// TestMemDeviceNoSpace: exceeding a MemDevice's hard capacity returns the
// typed ErrNoSpace sentinel.
func TestMemDeviceNoSpace(t *testing.T) {
	d := NewMemDevice(4096)
	if _, err := d.WriteAt(make([]byte, 8192), 0); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("expected ErrNoSpace, got %v", err)
	}
}

// TestClassifyErrors maps OS errno values onto the typed sentinels.
func TestClassifyErrors(t *testing.T) {
	if err := classify(syscall.ENOSPC); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("ENOSPC -> %v, want ErrNoSpace", err)
	}
	if err := classify(syscall.EIO); !errors.Is(err, ErrIO) {
		t.Fatalf("EIO -> %v, want ErrIO", err)
	}
	if err := classify(nil); err != nil {
		t.Fatalf("nil -> %v", err)
	}
}
