package segment

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/elcoosp/solera/internal/device"
)

// FuzzSegment exercises Append/Read with arbitrary inputs to ensure CRC32
// validation detects corruption, torn records are never returned, and the
// segment log never panics under fuzzed workloads.
func FuzzSegment(f *testing.F) {
	// Seed corpus: simple valid record.
	var key [32]byte
	key[0] = 0x42
	f.Add([]byte{})
	f.Add(key[:])

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 8 {
			return
		}
		dev := device.NewMemDevice(1 << 22)
		seg, err := Open(dev, 1<<22)
		if err != nil {
			t.Fatalf("open: %v", err)
		}

		pos := 0
		readU64 := func() uint64 {
			if uint64(pos)+8 > uint64(len(data)) {
				pos = 0
			}
			v := binary.LittleEndian.Uint64(data[pos : pos+8])
			pos += 8
			return v
		}
		readBytes := func(n int) []byte {
			b := make([]byte, n)
			for i := range b {
				b[i] = byte(readU64())
			}
			return b
		}

		type record struct {
			key  [32]byte
			data []byte
			off  int64
			live bool
		}
		var records []record

		for iter := 0; iter < 50; iter++ {
			op := readU64() % 4
			switch op {
			case 0: // Append
				var k [32]byte
				binary.LittleEndian.PutUint64(k[0:8], readU64())
				binary.LittleEndian.PutUint64(k[8:16], readU64())
				binary.LittleEndian.PutUint64(k[16:24], readU64())
				binary.LittleEndian.PutUint64(k[24:32], readU64())
				d := readBytes(int(readU64() % 4096))
				off, err := seg.Append(k, d)
				if err != nil {
					if errors.Is(err, ErrFull) {
						continue
					}
					t.Fatalf("append: %v", err)
				}
				records = append(records, record{key: k, data: d, off: off, live: true})
			case 1: // Read all records, verify CRC
				for _, r := range records {
					if !r.live {
						continue
					}
					gk, gd, err := seg.Read(r.off, nil)
					if err != nil {
						if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
							continue // record not yet durable; skip
						}
						t.Fatalf("read live record at off=%d: %v", r.off, err)
					}
					if gk != r.key {
						t.Fatalf("key mismatch on read")
					}
					if string(gd) != string(r.data) {
						t.Fatalf("data mismatch on read")
					}
				}
			case 2: // Corrupt a random record's payload (simulate torn write)
				if len(records) == 0 {
					continue
				}
				idx := readU64() % uint64(len(records))
				r := records[idx]
				if !r.live || len(r.data) == 0 {
					continue
				}
				corrupt := make([]byte, len(r.data))
				copy(corrupt, r.data)
				corrupt[0] ^= 0xFF
				if _, err := dev.WriteAt(corrupt, r.off+headerSize); err != nil {
					t.Fatalf("corrupt write: %v", err)
				}
				records[idx].live = false
			case 3: // Verify corrupted records return ErrTorn
				for _, r := range records {
					if !r.live {
						_, _, err := seg.Read(r.off, nil)
						if !errors.Is(err, ErrTorn) {
							if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
								continue // unreadable; acceptable
							}
							t.Fatalf("corrupted record should return ErrTorn, got %v", err)
						}
					}
				}
			}
		}
	})
}
