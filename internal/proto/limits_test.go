package proto

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

// TestDecodeRejectsOversizedFrame verifies that a declared datalen above
// MaxData is rejected before any allocation (H06 gate).
func TestDecodeRejectsOversizedFrame(t *testing.T) {
	var hdr [headerSize]byte
	binary.LittleEndian.PutUint16(hdr[0:2], magic)
	hdr[2] = byte(OpPut)
	binary.LittleEndian.PutUint32(hdr[8:12], MaxData+1)

	_, err := Decode(bytes.NewReader(hdr[:]))
	if !errors.Is(err, errLarge) {
		t.Fatalf("expected errLarge for datalen=%d, got %v", MaxData+1, err)
	}
}

// TestDecodePartialFrameIsError verifies a truncated frame never yields a
// partial success.
func TestDecodePartialFrameIsError(t *testing.T) {
	var buf bytes.Buffer
	if err := (&Frame{Op: OpPut, Seq: 1, Key: [32]byte{1}, Data: []byte("hello")}).Encode(&buf); err != nil {
		t.Fatalf("encode: %v", err)
	}
	raw := buf.Bytes()
	for _, n := range []int{0, 1, headerSize - 1, headerSize + 4, len(raw) - 1} {
		f, err := Decode(bytes.NewReader(raw[:n]))
		if !errors.Is(err, errClosed) {
			t.Fatalf("truncated frame of %d bytes: expected errClosed, got %v (frame %+v)", n, err, f)
		}
	}
}

// TestDecodeRejectsBadMagic verifies the magic guard.
func TestDecodeRejectsBadMagic(t *testing.T) {
	var hdr [headerSize]byte
	binary.LittleEndian.PutUint16(hdr[0:2], 0x0000)
	if _, err := Decode(bytes.NewReader(hdr[:])); !errors.Is(err, errMagic) {
		t.Fatalf("expected errMagic, got %v", err)
	}
	_ = io.EOF
}
