// Package checkpoint implements atomic, integrity-checked snapshots of the
// mover's live key set over a write-ahead log.
//
// A checkpoint writes to a temporary file in the same directory, fsyncs it,
// renames it over the destination and fsyncs the directory, so a crash leaves
// either the previous checkpoint or the new one, never a partial file. The body
// carries a CRC32C; a mismatched CRC or truncated file is ErrCheckpointCorrupt.
// A checkpoint written by an incompatible major format version is
// ErrSchemaIncompatible. The binary layout is in docs/CHECKPOINT_FORMAT.md.
package checkpoint

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"

	"github.com/elcoosp/solera/internal/soleraerr"
)

const (
	magic        = "SOLC"
	versionMajor = 1
	versionMinor = 0
	headerSize   = 32
	maxRecords   = 1 << 24
	maxPayload   = 1 << 22
	traceSize    = 16
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

// Record is one live key in a checkpoint.
type Record struct {
	Key   [32]byte
	Flags uint32
	Trace [traceSize]byte
	Data  []byte
}

// Checkpoint is a validated snapshot: the live records and the log offset at
// which the snapshot was taken.
type Checkpoint struct {
	LogOffset int64
	Records   []Record
}

// Write atomically writes cp to path (temp file + fsync + rename + dir fsync).
func Write(path string, cp Checkpoint) error {
	body, err := encodeBody(cp.Records)
	if err != nil {
		return err
	}
	header := make([]byte, headerSize)
	copy(header[0:4], magic)
	binary.LittleEndian.PutUint16(header[4:6], versionMajor)
	binary.LittleEndian.PutUint16(header[6:8], versionMinor)
	binary.LittleEndian.PutUint64(header[8:16], uint64(cp.LogOffset))
	binary.LittleEndian.PutUint32(header[16:20], uint32(len(cp.Records)))
	binary.LittleEndian.PutUint32(header[20:24], crc32.Checksum(body, crcTable))

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".checkpoint-*.tmp")
	if err != nil {
		return fmt.Errorf("solera: checkpoint temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if _, err := tmp.Write(header); err != nil {
		cleanup()
		return fmt.Errorf("solera: checkpoint write header: %w", err)
	}
	if _, err := tmp.Write(body); err != nil {
		cleanup()
		return fmt.Errorf("solera: checkpoint write body: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("solera: checkpoint fsync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("solera: checkpoint close: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("solera: checkpoint rename: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Read loads and validates a checkpoint.
func Read(path string) (Checkpoint, error) {
	var cp Checkpoint
	raw, err := os.ReadFile(path)
	if err != nil {
		return cp, fmt.Errorf("solera: read checkpoint: %w", err)
	}
	if len(raw) < headerSize {
		return cp, fmt.Errorf("solera: checkpoint too short (%d bytes): %w", len(raw), soleraerr.ErrCheckpointCorrupt)
	}
	if string(raw[0:4]) != magic {
		return cp, fmt.Errorf("solera: checkpoint bad magic: %w", soleraerr.ErrCheckpointCorrupt)
	}
	major := binary.LittleEndian.Uint16(raw[4:6])
	// minor is forward-compatible: a newer minor reader may add fields.
	_ = binary.LittleEndian.Uint16(raw[6:8])
	if major != versionMajor {
		return cp, fmt.Errorf("solera: checkpoint major version %d (want %d): %w", major, versionMajor, soleraerr.ErrSchemaIncompatible)
	}
	cp.LogOffset = int64(binary.LittleEndian.Uint64(raw[8:16]))
	count := binary.LittleEndian.Uint32(raw[16:20])
	wantCRC := binary.LittleEndian.Uint32(raw[20:24])
	if cp.LogOffset < 0 || count > maxRecords {
		return cp, fmt.Errorf("solera: checkpoint header out of range: %w", soleraerr.ErrCheckpointCorrupt)
	}
	body := raw[headerSize:]
	if crc32.Checksum(body, crcTable) != wantCRC {
		return cp, fmt.Errorf("solera: checkpoint crc mismatch: %w", soleraerr.ErrCheckpointCorrupt)
	}
	recs, err := decodeBody(body, int(count))
	if err != nil {
		return cp, err
	}
	cp.Records = recs
	return cp, nil
}

func encodeBody(recs []Record) ([]byte, error) {
	total := 0
	for _, r := range recs {
		if len(r.Data) > maxPayload {
			return nil, fmt.Errorf("solera: checkpoint record too large: %w", soleraerr.ErrCheckpointCorrupt)
		}
		total += 32 + 4 + 4 + traceSize + len(r.Data)
	}
	body := make([]byte, 0, total)
	for _, r := range recs {
		body = append(body, r.Key[:]...)
		var hdr [8]byte
		binary.LittleEndian.PutUint32(hdr[0:4], uint32(len(r.Data)))
		binary.LittleEndian.PutUint32(hdr[4:8], r.Flags)
		body = append(body, hdr[:]...)
		body = append(body, r.Trace[:]...)
		body = append(body, r.Data...)
	}
	return body, nil
}

func decodeBody(body []byte, count int) ([]Record, error) {
	recs := make([]Record, 0, count)
	off := 0
	for i := 0; i < count; i++ {
		if off+32+8+traceSize > len(body) {
			return nil, fmt.Errorf("solera: checkpoint truncated at record %d: %w", i, soleraerr.ErrCheckpointCorrupt)
		}
		var r Record
		copy(r.Key[:], body[off:off+32])
		off += 32
		length := int(binary.LittleEndian.Uint32(body[off : off+4]))
		r.Flags = binary.LittleEndian.Uint32(body[off+4 : off+8])
		off += 8
		copy(r.Trace[:], body[off:off+traceSize])
		off += traceSize
		if length < 0 || length > maxPayload || off+length > len(body) {
			return nil, fmt.Errorf("solera: checkpoint bad length at record %d: %w", i, soleraerr.ErrCheckpointCorrupt)
		}
		r.Data = append([]byte(nil), body[off:off+length]...)
		off += length
		recs = append(recs, r)
	}
	if off != len(body) {
		return nil, fmt.Errorf("solera: checkpoint has %d trailing bytes: %w", len(body)-off, soleraerr.ErrCheckpointCorrupt)
	}
	return recs, nil
}

// IsNotExist reports whether err is a missing-checkpoint error.
func IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
