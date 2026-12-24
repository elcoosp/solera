package device

import (
	"path/filepath"
	"runtime"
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
