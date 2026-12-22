package device

import (
	"path/filepath"
	"testing"
)

func TestOSDeviceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dev.bin")
	d, err := Open(path, false)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = d.Close() }()

	data := bytesRepeat(0x7f, 1000)
	if _, err := d.WriteAt(data, 0); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := d.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	buf := make([]byte, len(data))
	if _, err := d.ReadAt(buf, 0); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != string(data) {
		t.Fatal("os device data mismatch")
	}
	sz, err := d.Size()
	if err != nil {
		t.Fatalf("size: %v", err)
	}
	if sz != int64(len(data)) {
		t.Fatalf("size mismatch: %d", sz)
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}
