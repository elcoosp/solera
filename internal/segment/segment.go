// Package segment implements an append-only segment log on top of a Device.
// Each record carries a per-record header (key, length, CRC32C) so a torn or
// corrupt record is detected on read.
package segment

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"sync"

	"github.com/elcoosp/solera/internal/device"
)

// ErrTorn is returned when a record's CRC check fails (torn write).
var ErrTorn = errors.New("solera: torn record")

// ErrFull is returned when a segment has no room for a new record.
var ErrFull = errors.New("solera: segment full")

// ErrKeyMismatch is returned when a record's key does not match the expected key.
var ErrKeyMismatch = errors.New("solera: key mismatch")

const (
	headerSize = 40 // key(32) + length(4) + crc(4)
	maxRecord  = 1 << 22
)

// Segment is an append-only log of records. Writes go to one Device; the
// segment rolls when it reaches maxSize.
type Segment struct {
	dev  device.Device
	mu   sync.Mutex
	size int64
	max  int64
}

// Open wraps an existing Device as a Segment starting at its current size.
func Open(dev device.Device, maxSize int64) (*Segment, error) {
	sz, err := dev.Size()
	if err != nil {
		return nil, fmt.Errorf("solera: segment open size: %w", err)
	}
	return &Segment{dev: dev, size: sz, max: maxSize}, nil
}

// crcHeader computes CRC32 over key, length, and data.
func crcHeader(key [32]byte, length uint32, data []byte) uint32 {
	h := crc32.NewIEEE()
	h.Write(key[:])
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], length)
	h.Write(lenBuf[:])
	h.Write(data)
	return h.Sum32()
}

// Append writes a record and returns its offset. It is safe for concurrent use.
func (s *Segment) Append(key [32]byte, data []byte) (int64, error) {
	if uint32(len(data)) > maxRecord {
		return 0, errors.New("solera: record too large")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	off := s.size
	if off+int64(headerSize)+int64(len(data)) > s.max {
		return 0, ErrFull
	}
	crc := crcHeader(key, uint32(len(data)), data)
	var header [headerSize]byte
	copy(header[:32], key[:])
	binary.LittleEndian.PutUint32(header[32:36], uint32(len(data)))
	binary.LittleEndian.PutUint32(header[36:40], crc)
	if _, err := s.dev.WriteAt(header[:], off); err != nil {
		return 0, fmt.Errorf("solera: segment write header at %d: %w", off, err)
	}
	if _, err := s.dev.WriteAt(data, off+headerSize); err != nil {
		return 0, fmt.Errorf("solera: segment write data at %d: %w", off+headerSize, err)
	}
	s.size += int64(headerSize) + int64(len(data))
	return off, nil
}

// Read reads the record at offset, verifying its CRC and key. A mismatched CRC
// returns ErrTorn; a key mismatch returns ErrKeyMismatch.
func (s *Segment) Read(offset int64, expectKey *[32]byte) (key [32]byte, data []byte, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var header [headerSize]byte
	if _, err := s.dev.ReadAt(header[:], offset); err != nil {
		return key, nil, fmt.Errorf("solera: segment read header at %d: %w", offset, err)
	}
	copy(key[:], header[:32])
	length := int(binary.LittleEndian.Uint32(header[32:36]))
	crcStored := binary.LittleEndian.Uint32(header[36:40])
	if length < 0 || length > maxRecord {
		return key, nil, ErrTorn
	}
	data = make([]byte, length)
	if _, err := s.dev.ReadAt(data, offset+headerSize); err != nil {
		return key, nil, fmt.Errorf("solera: segment read data at %d: %w", offset+headerSize, err)
	}
	crcCalc := crcHeader(key, uint32(length), data)
	if crcCalc != crcStored {
		return key, nil, ErrTorn
	}
	if expectKey != nil && key != *expectKey {
		return key, nil, ErrKeyMismatch
	}
	return key, data, nil
}

// Size returns the number of bytes appended to this segment.
func (s *Segment) Size() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}
