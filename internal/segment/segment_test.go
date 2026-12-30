package segment

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/soleraerr"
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

// TestUnknownFlagsAreSchemaIncompatible: a record with a reserved flag bit is
// rejected as a schema violation (not silently treated as data).
func TestUnknownFlagsAreSchemaIncompatible(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := seg.AppendRecord([32]byte{1}, []byte("x"), Flags(1<<3)); !errors.Is(err, soleraerr.ErrSchemaIncompatible) {
		t.Fatalf("expected ErrSchemaIncompatible on encode, got %v", err)
	}
	// Craft a valid record then flip a reserved flag bit in the header.
	off, err := seg.Append([32]byte{1}, []byte("hello"))
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	var flagBuf [4]byte
	binary.LittleEndian.PutUint32(flagBuf[:], uint32(1<<5))
	if _, err := dev.WriteAt(flagBuf[:], off+40); err != nil {
		t.Fatalf("corrupt flags: %v", err)
	}
	if _, err := seg.ReadRecord(off); !errors.Is(err, soleraerr.ErrSchemaIncompatible) {
		t.Fatalf("expected ErrSchemaIncompatible on decode, got %v", err)
	}
}

// TestTraceIDRoundTrip: a record's trace ID survives write and read.
func TestTraceIDRoundTrip(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	var traceID [TraceIDSize]byte
	copy(traceID[:], "0123456789abcdef")
	off, err := seg.AppendRecordTraced([32]byte{2}, []byte("data"), FlagData, traceID)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	rec, err := seg.ReadRecord(off)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if rec.TraceID != traceID {
		t.Fatalf("trace mismatch: %x vs %x", rec.TraceID, traceID)
	}
}

// TestReadIntoReusesScratch verifies ReadInto fills a caller scratch buffer and
// accepts it again for a smaller record, and that a key mismatch is reported.
func TestReadIntoReusesScratch(t *testing.T) {
	dev := device.NewMemDevice(1 << 20)
	seg, err := Open(dev, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	key := [32]byte{0x42}
	want := bytesRepeat(0xcd, 4096)
	off, err := seg.Append(key, want)
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	scratch := make([]byte, 0, 8192)
	_, got, err := seg.ReadInto(off, &key, scratch)
	if err != nil {
		t.Fatalf("read into: %v", err)
	}
	if string(got) != string(want) {
		t.Fatal("data mismatch with cold scratch")
	}
	// The returned slice is the scratch itself: a second call reuses it.
	got[0] = 0
	_, got2, err := seg.ReadInto(off, &key, got)
	if err != nil {
		t.Fatalf("read into reused scratch: %v", err)
	}
	if &got2[0] != &scratch[:cap(scratch)][0] {
		t.Fatal("ReadInto did not reuse the caller scratch buffer")
	}
	if string(got2) != string(want) {
		t.Fatal("data mismatch with reused scratch")
	}
	other := [32]byte{0x7f}
	if _, _, err := seg.ReadInto(off, &other, got2); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("got err %v, want ErrKeyMismatch", err)
	}
}
