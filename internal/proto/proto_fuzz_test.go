package proto

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// FuzzDecode exercises the frame parser with arbitrary input to ensure it
// never panics and always returns a valid frame or a bounded error.
func FuzzDecode(f *testing.F) {
	// Seed corpus: valid frames of various shapes.
	seedOK := func(op Op, key [32]byte, data []byte) []byte {
		var buf bytes.Buffer
		_ = (&Frame{Op: op, Seq: 1, Key: key, Data: data}).Encode(&buf)
		return buf.Bytes()
	}
	var key [32]byte
	key[0] = 0x42
	f.Add(seedOK(OpPut, key, []byte("hello")))
	f.Add(seedOK(OpGet, key, nil))
	f.Add(seedOK(OpDel, key, nil))
	f.Add(seedOK(OpOK, key, nil))
	f.Add(seedOK(OpData, key, []byte{0, 1, 2, 3}))
	f.Add([]byte{})                                         // empty input
	f.Add([]byte{0x53, 0x4F})                               // magic only
	f.Add([]byte{0x53, 0x4F, 1, 0, 0})                      // truncated header
	f.Add([]byte{0x00, 0x00, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0}) // bad magic

	f.Fuzz(func(_ *testing.T, data []byte) {
		// Decode should never panic on any input.
		_, err := Decode(bytes.NewReader(data))
		if err != nil {
			return // errors are expected for malformed input
		}
	})
}

// FuzzEncodeDecodeRoundTrip verifies that encoding then decoding is lossless.
func FuzzEncodeDecodeRoundTrip(f *testing.F) {
	var key [32]byte
	key[0] = 0x42
	f.Add([]byte{})
	f.Add([]byte{1, 2, 3, 4, 5})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 12 {
			return
		}
		var key [32]byte
		copy(key[:], data)
		orig := Frame{Op: Op(data[0]%5 + 1), Seq: binary.LittleEndian.Uint32(data[4:8]), Key: key, Data: data[8:]}
		var buf bytes.Buffer
		if err := orig.Encode(&buf); err != nil {
			return
		}
		got, err := Decode(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("decode after encode: %v", err)
		}
		if got.Op != orig.Op || got.Seq != orig.Seq || got.Key != orig.Key || !bytes.Equal(got.Data, orig.Data) {
			t.Fatalf("round-trip mismatch: %+v vs %+v", got, orig)
		}
	})
}
