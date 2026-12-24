// Package segment implements an append-only segment log on top of a Device.
//
// Record layout (format v1, little-endian):
//
//	key      [32]byte
//	length   uint32   payload length
//	crc      uint32   CRC32C over key || length || flags || payload
//	flags    uint32   0 = data, 1 = delete tombstone
//	payload  [length]byte
//
// Every Append is fsync-before-ack: the device is synced before Append returns
// nil, so an acknowledged record survives a crash. A record whose CRC does not
// match, or whose declared length is impossible, is a torn tail: Replay stops
// there and truncates the log at the last valid record boundary.
package segment

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"sync"

	"github.com/elcoosp/solera/internal/device"
)

var (
	// ErrTorn is returned when a record's CRC check fails (torn write).
	ErrTorn = errors.New("solera: torn record")
	// ErrFull is returned when a segment has no room for a new record.
	ErrFull = errors.New("solera: segment full")
	// ErrKeyMismatch is returned when a record's key does not match the expected key.
	ErrKeyMismatch = errors.New("solera: key mismatch")
	// ErrTooLarge is returned when a record payload exceeds maxRecord.
	ErrTooLarge = errors.New("solera: record too large")
	// ErrTombstone is returned by Read when the record is a delete tombstone.
	ErrTombstone = errors.New("solera: tombstone record")
)

// Flags is the record kind stored in the header.
type Flags uint32

const (
	// FlagData marks a record that carries block data.
	FlagData Flags = 0
	// FlagTombstone marks a delete: the key no longer exists.
	FlagTombstone Flags = 1
)

const (
	// HeaderSize is the on-disk size of a record header in bytes.
	HeaderSize = 44 // key(32) + length(4) + crc(4) + flags(4)
	headerSize = HeaderSize
	maxRecord  = 1 << 22
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// Record is one decoded log record.
type Record struct {
	Key    [32]byte
	Data   []byte
	Flags  Flags
	Offset int64
	Size   int64 // total bytes the record occupies in the log
}

// Segment is an append-only log of records. Writes go to one Device; the
// segment rolls when it reaches maxSize.
type Segment struct {
	dev  device.Device
	mu   sync.Mutex
	size int64
	max  int64
}

// Open wraps an existing Device as a Segment starting at its current size.
// Use OpenReplay to recover an existing log from offset zero.
func Open(dev device.Device, maxSize int64) (*Segment, error) {
	sz, err := dev.Size()
	if err != nil {
		return nil, fmt.Errorf("solera: segment open size: %w", err)
	}
	return &Segment{dev: dev, size: sz, max: maxSize}, nil
}

// OpenReplay opens a segment and replays it from offset zero, truncating a torn
// tail. It returns the segment and every valid record in log order.
func OpenReplay(dev device.Device, maxSize int64) (*Segment, []Record) {
	s := &Segment{dev: dev, max: maxSize}
	return s, s.Replay()
}

// Close closes the underlying device.
func (s *Segment) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.dev.Close(); err != nil {
		return fmt.Errorf("solera: segment close: %w", err)
	}
	return nil
}

// crcHeader computes CRC32C over key, length, flags and data.
func crcHeader(key [32]byte, length uint32, flags Flags, data []byte) uint32 {
	h := crc32.New(crcTable)
	_, _ = h.Write(key[:])
	var meta [8]byte
	binary.LittleEndian.PutUint32(meta[0:4], length)
	binary.LittleEndian.PutUint32(meta[4:8], uint32(flags))
	_, _ = h.Write(meta[:])
	_, _ = h.Write(data)
	return h.Sum32()
}

// Append writes a data record and returns its offset. It fsyncs the device
// before returning (write-ahead, fsync-before-ack). It is safe for concurrent
// use.
func (s *Segment) Append(key [32]byte, data []byte) (int64, error) {
	return s.AppendRecord(key, data, FlagData)
}

// AppendTombstone writes a delete tombstone for key, fsyncing before return.
func (s *Segment) AppendTombstone(key [32]byte) (int64, error) {
	return s.AppendRecord(key, nil, FlagTombstone)
}

// AppendRecord writes a record with the given flags and fsyncs before
// returning. An error means the record is not acknowledged; the log may still
// contain it (at-least-once), and a torn write is truncated on replay.
func (s *Segment) AppendRecord(key [32]byte, data []byte, flags Flags) (int64, error) {
	if len(data) > maxRecord {
		return 0, ErrTooLarge
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	off := s.size
	recSize := int64(headerSize) + int64(len(data))
	if off+recSize > s.max {
		return 0, ErrFull
	}
	if err := s.writeRecordLocked(off, key, data, flags); err != nil {
		return 0, err
	}
	s.size = off + recSize
	return off, nil
}

// writeRecordLocked writes one framed record at off and fsyncs. Caller holds
// s.mu and has already checked that off+recordSize <= s.max.
func (s *Segment) writeRecordLocked(off int64, key [32]byte, data []byte, flags Flags) error {
	crc := crcHeader(key, uint32(len(data)), flags, data)
	var header [headerSize]byte
	copy(header[:32], key[:])
	binary.LittleEndian.PutUint32(header[32:36], uint32(len(data)))
	binary.LittleEndian.PutUint32(header[36:40], crc)
	binary.LittleEndian.PutUint32(header[40:44], uint32(flags))
	if _, err := s.dev.WriteAt(header[:], off); err != nil {
		return fmt.Errorf("solera: segment write header at %d: %w", off, err)
	}
	if len(data) > 0 {
		if _, err := s.dev.WriteAt(data, off+headerSize); err != nil {
			return fmt.Errorf("solera: segment write data at %d: %w", off+headerSize, err)
		}
	}
	if err := s.dev.Sync(); err != nil {
		return fmt.Errorf("solera: segment sync at %d: %w", off, err)
	}
	return nil
}

// RewriteRecord is one record to lay down during Rewrite.
type RewriteRecord struct {
	Key   [32]byte
	Data  []byte
	Flags Flags
}

// Rewrite replaces the whole log with recs in order, starting at offset 0, and
// returns each record's new offset. It is how compaction reclaims stale
// records. The caller must ensure no reader relies on old offsets afterwards.
func (s *Segment) Rewrite(recs []RewriteRecord) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	offs := make([]int64, len(recs))
	off := int64(0)
	for i, r := range recs {
		if len(r.Data) > maxRecord {
			return nil, ErrTooLarge
		}
		recSize := int64(headerSize) + int64(len(r.Data))
		if off+recSize > s.max {
			return nil, ErrFull
		}
		if err := s.writeRecordLocked(off, r.Key, r.Data, r.Flags); err != nil {
			return nil, err
		}
		offs[i] = off
		off += recSize
	}
	s.size = off
	return offs, nil
}

// Read reads the record at offset, verifying its CRC and key. A mismatched CRC
// returns ErrTorn; a key mismatch returns ErrKeyMismatch; a tombstone returns
// ErrTombstone.
func (s *Segment) Read(offset int64, expectKey *[32]byte) (key [32]byte, data []byte, err error) {
	rec, err := s.ReadRecord(offset)
	if err != nil {
		return rec.Key, nil, err
	}
	if expectKey != nil && rec.Key != *expectKey {
		return rec.Key, nil, ErrKeyMismatch
	}
	if rec.Flags == FlagTombstone {
		return rec.Key, nil, ErrTombstone
	}
	return rec.Key, rec.Data, nil
}

// ReadRecord decodes and validates the record at offset.
func (s *Segment) ReadRecord(offset int64) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readRecordLocked(offset)
}

func (s *Segment) readRecordLocked(offset int64) (Record, error) {
	var rec Record
	var header [headerSize]byte
	if _, err := s.dev.ReadAt(header[:], offset); err != nil {
		return rec, fmt.Errorf("solera: segment read header at %d: %w", offset, err)
	}
	copy(rec.Key[:], header[:32])
	length := binary.LittleEndian.Uint32(header[32:36])
	crcStored := binary.LittleEndian.Uint32(header[36:40])
	rec.Flags = Flags(binary.LittleEndian.Uint32(header[40:44]))
	rec.Offset = offset
	rec.Size = int64(headerSize) + int64(length)
	if length > maxRecord {
		return rec, ErrTorn
	}
	if rec.Flags != FlagData && rec.Flags != FlagTombstone {
		return rec, ErrTorn
	}
	if length > 0 {
		rec.Data = make([]byte, length)
		if _, err := s.dev.ReadAt(rec.Data, offset+headerSize); err != nil {
			return rec, fmt.Errorf("solera: segment read data at %d: %w", offset+headerSize, err)
		}
	}
	if crcHeader(rec.Key, length, rec.Flags, rec.Data) != crcStored {
		return rec, ErrTorn
	}
	return rec, nil
}

// Replay scans the log from offset zero and returns every valid record in
// order. On a torn or unreadable tail it stops and truncates the log at the
// last valid record boundary, so subsequent appends reuse the torn space.
func (s *Segment) Replay() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	var records []Record
	off := int64(0)
	for off+int64(headerSize) <= s.max {
		rec, err := s.readRecordLocked(off)
		if err != nil {
			if errors.Is(err, ErrTorn) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			// A slog-free structural stop: any read error at the tail ends
			// replay and the tail is truncated.
			break
		}
		records = append(records, rec)
		off = rec.Offset + rec.Size
	}
	s.size = off
	return records
}

// Size returns the number of bytes appended to this segment.
func (s *Segment) Size() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}
