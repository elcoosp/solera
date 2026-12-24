package segment

import (
	"errors"
	"testing"

	"github.com/elcoosp/solera/internal/device"
)

// TestAppendRead is the S05 acceptance path: records appended to a segment are
// read back byte-identical with their keys.
func TestAppendRead(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	records := [][2][]byte{
		{[]byte("key-one"), []byte("hello world")},
		{[]byte("key-two"), bytesRepeat(0xab, 1000)},
		{[]byte("key-three"), bytesRepeat(0, 64<<10)},
	}
	offsets := make([]int64, 0, len(records))
	for i, r := range records {
		var key [32]byte
		copy(key[:], r[0])
		off, err := seg.Append(key, r[1])
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		offsets = append(offsets, off)
	}
	for i, r := range records {
		var key [32]byte
		copy(key[:], r[0])
		gotKey, gotData, err := seg.Read(offsets[i], nil)
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if gotKey != key {
			t.Fatalf("read %d: key mismatch", i)
		}
		if string(gotData) != string(r[1]) {
			t.Fatalf("read %d: data mismatch", i)
		}
	}
}

// TestTornRecordDetected corrupts a payload byte and verifies Read reports
// ErrTorn (the S05 acceptance criterion).
func TestTornRecordDetected(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	var key [32]byte
	copy(key[:], "torn-key")
	data := bytesRepeat(0x42, 100)
	off, err := seg.Append(key, data)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	// Corrupt one byte in the payload region (after the 40-byte header).
	if _, err := dev.WriteAt([]byte{0xff}, off+headerSize+10); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if _, _, err := seg.Read(off, nil); !errors.Is(err, ErrTorn) {
		t.Fatalf("expected ErrTorn, got %v", err)
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}
