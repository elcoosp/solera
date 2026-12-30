// Package segment implements an append-only segment log on top of a Device.
//
// Record layout (format v2, little-endian):
//
//	key      [32]byte
//	length   uint32   payload length
//	crc      uint32   CRC32C over key || length || flags || traceID || payload
//	flags    uint32   0 = data, bit0 = delete tombstone, other bits reserved (must be 0)
//	traceID  [16]byte lineage trace identifier carried end to end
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
	"sync"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/soleraerr"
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
	HeaderSize = 60 // key(32) + length(4) + crc(4) + flags(4) + traceID(16)
	headerSize = HeaderSize
	maxRecord  = 1 << 22
	// TraceIDSize is the size of the lineage trace identifier in a record.
	TraceIDSize = 16
	// validFlagsMask marks the flag bits this version understands; any other
	// bit is an incompatible schema and is rejected (docs/SCHEMA_EVOLUTION.md).
	validFlagsMask Flags = FlagTombstone
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// Record is one decoded log record.
type Record struct {
	Key     [32]byte
	Data    []byte
	Flags   Flags
	TraceID [TraceIDSize]byte
	Offset  int64
	Size    int64 // total bytes the record occupies in the log
}

// Segment is an append-only log of records. Writes go to one Device; the
// segment rolls when it reaches maxSize.
type Segment struct {
	dev  device.Device
	mu   sync.Mutex
	size int64
	max  int64
	hdr  [headerSize]byte
	crc  [32 + 8 + TraceIDSize]byte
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

// crcHeader computes CRC32C over key, length, flags, traceID and data.
// Caller holds s.mu, which guards the shared input buffer.
func (s *Segment) crcHeader(key [32]byte, length uint32, flags Flags, traceID [TraceIDSize]byte, data []byte) uint32 {
	copy(s.crc[:32], key[:])
	binary.LittleEndian.PutUint32(s.crc[32:36], length)
	binary.LittleEndian.PutUint32(s.crc[36:40], uint32(flags))
	copy(s.crc[40:56], traceID[:])
	c := crc32.Update(0, crcTable, s.crc[:])
	return crc32.Update(c, crcTable, data)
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

// AppendRecordTraced writes a record carrying a lineage trace ID.
func (s *Segment) AppendRecordTraced(key [32]byte, data []byte, flags Flags, traceID [TraceIDSize]byte) (int64, error) {
	return s.appendRecord(key, data, flags, traceID)
}

// AppendRecord writes a record with the given flags and fsyncs before
// returning. An error means the record is not acknowledged; the log may still
// contain it (at-least-once), and a torn write is truncated on replay.
func (s *Segment) AppendRecord(key [32]byte, data []byte, flags Flags) (int64, error) {
	return s.appendRecord(key, data, flags, [TraceIDSize]byte{})
}

func (s *Segment) appendRecord(key [32]byte, data []byte, flags Flags, traceID [TraceIDSize]byte) (int64, error) {
	if len(data) > maxRecord {
		return 0, ErrTooLarge
	}
	if flags&^validFlagsMask != 0 {
		return 0, fmt.Errorf("solera: unknown record flags %#x: %w", flags, soleraerr.ErrSchemaIncompatible)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	off := s.size
	recSize := int64(headerSize) + int64(len(data))
	if off+recSize > s.max {
		return 0, ErrFull
	}
	if err := s.writeRecordLocked(off, key, data, flags, traceID); err != nil {
		return 0, err
	}
	s.size = off + recSize
	return off, nil
}

// writeRecordLocked writes one framed record at off and fsyncs. Caller holds
// s.mu and has already checked that off+recordSize <= s.max.
func (s *Segment) writeRecordLocked(off int64, key [32]byte, data []byte, flags Flags, traceID [TraceIDSize]byte) error {
	crc := s.crcHeader(key, uint32(len(data)), flags, traceID, data)
	header := &s.hdr
	copy(header[:32], key[:])
	binary.LittleEndian.PutUint32(header[32:36], uint32(len(data)))
	binary.LittleEndian.PutUint32(header[36:40], crc)
	binary.LittleEndian.PutUint32(header[40:44], uint32(flags))
	copy(header[44:60], traceID[:])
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
	Key     [32]byte
	Data    []byte
	Flags   Flags
	TraceID [TraceIDSize]byte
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
		if r.Flags&^validFlagsMask != 0 {
			return nil, fmt.Errorf("solera: unknown record flags %#x: %w", r.Flags, soleraerr.ErrSchemaIncompatible)
		}
		recSize := int64(headerSize) + int64(len(r.Data))
		if off+recSize > s.max {
			return nil, ErrFull
		}
		if err := s.writeRecordLocked(off, r.Key, r.Data, r.Flags, r.TraceID); err != nil {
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
	return s.ReadInto(offset, expectKey, nil)
}

// ReadRecord decodes and validates the record at offset.
func (s *Segment) ReadRecord(offset int64) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readRecordLocked(offset)
}

// ReadInto reads the record at offset, using scratch for the payload when it is
// large enough. The returned data slice aliases scratch and is only valid until
// the next call reusing it.
func (s *Segment) ReadInto(offset int64, expectKey *[32]byte, scratch []byte) (key [32]byte, data []byte, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.readRecordIntoLocked(offset, scratch)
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

func (s *Segment) readRecordLocked(offset int64) (Record, error) {
	return s.readRecordIntoLocked(offset, nil)
}

func (s *Segment) readRecordIntoLocked(offset int64, scratch []byte) (Record, error) {
	var rec Record
	header := s.hdr[:]
	if _, err := s.dev.ReadAt(header, offset); err != nil {
		return rec, fmt.Errorf("solera: segment read header at %d: %w", offset, err)
	}
	copy(rec.Key[:], header[:32])
	length := binary.LittleEndian.Uint32(header[32:36])
	crcStored := binary.LittleEndian.Uint32(header[36:40])
	rec.Flags = Flags(binary.LittleEndian.Uint32(header[40:44]))
	copy(rec.TraceID[:], header[44:60])
	rec.Offset = offset
	rec.Size = int64(headerSize) + int64(length)
	if length > maxRecord {
		return rec, ErrTorn
	}
	if rec.Flags&^validFlagsMask != 0 {
		return rec, fmt.Errorf("solera: unknown record flags %#x: %w", rec.Flags, soleraerr.ErrSchemaIncompatible)
	}
	if length > 0 {
		if cap(scratch) >= int(length) {
			rec.Data = scratch[:length]
		} else {
			rec.Data = make([]byte, length)
		}
		if _, err := s.dev.ReadAt(rec.Data, offset+headerSize); err != nil {
			return rec, fmt.Errorf("solera: segment read data at %d: %w", offset+headerSize, err)
		}
	}
	if s.crcHeader(rec.Key, length, rec.Flags, rec.TraceID, rec.Data) != crcStored {
		return rec, ErrTorn
	}
	return rec, nil
}

// Replay scans the log from offset zero and returns every valid record in
// order. On a torn or unreadable tail it stops and truncates the log at the
// last valid record boundary, so subsequent appends reuse the torn space.
func (s *Segment) Replay() []Record {
	records, _, _ := s.ReplayReport()
	return records
}

// ReplayReport is Replay with diagnostics: stopped is true when replay ended
// at a torn or unreadable record rather than at the log's end, and end is the
// offset of the last valid record (the truncation point).
func (s *Segment) ReplayReport() (records []Record, stopped bool, end int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	off := int64(0)
	for off+int64(headerSize) <= s.max {
		rec, err := s.readRecordLocked(off)
		if err != nil {
			stopped = true
			break
		}
		records = append(records, rec)
		off = rec.Offset + rec.Size
	}
	s.size = off
	return records, stopped, off
}

// Size returns the number of bytes appended to this segment.
func (s *Segment) Size() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}
