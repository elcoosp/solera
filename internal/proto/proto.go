// Package proto implements the Solera binary wire protocol over UDS.
//
// Frame layout (little-endian):
//
//	header: magic(2) op(1) flags(1) seq(4) datalen(4) = 12 bytes
//	key:    32 bytes
//	data:   datalen bytes
//
// Client->server ops: PUT GET RELEASE DELETE.
// Server->client ops: OK ERR DATA.
package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/elcoosp/solera/internal/arena"
)

// Handle references a block in the shared arena.
type Handle = arena.Handle

// MaxData is the maximum frame data size (1 MiB), a DoS guard.
const (
	MaxData = 1 << 20
)

const (
	magic      = 0x534F // "SO"
	headerSize = 12     // magic(2) + op(1) + flags(1) + seq(4) + datalen(4)
	keySize    = 32
)

var (
	errMagic  = errors.New("solera: bad magic")
	errFrame  = errors.New("solera: bad frame")
	errLarge  = errors.New("solera: frame too large")
	errClosed = errors.New("solera: connection closed")
	// ErrNotFound is returned when a key is not present.
	ErrNotFound = errors.New("solera: not found")
)

// Op is a frame operation code.
type Op uint8

const (
	// OpPut writes a block into the cache.
	OpPut Op = 1
	// OpGet reads a block from the cache.
	OpGet Op = 2
	// OpDel deletes a block from the cache.
	OpDel Op = 3
	// OpRel releases a pinned block.
	OpRel Op = 4

	// OpOK indicates a successful operation.
	OpOK Op = 0x80
	// OpErr indicates an error response.
	OpErr Op = 0x81
	// OpData carries block data in a Get response.
	OpData Op = 0x82
	// OpNotFound indicates the key was not found.
	OpNotFound Op = 0x83
	// OpBackpressure indicates the request was refused at a bounded limit and
	// may be retried; no record was dropped.
	OpBackpressure Op = 0x84
)

// Frame is a single protocol message.
type Frame struct {
	Op   Op
	Seq  uint32
	Key  [32]byte
	Data []byte
}

// knownOp reports whether op is a defined wire operation.
func knownOp(op Op) bool {
	switch op {
	case OpPut, OpGet, OpDel, OpRel, OpOK, OpErr, OpData, OpNotFound, OpBackpressure:
		return true
	default:
		return false
	}
}

// Encode writes the frame to w. A frame whose data exceeds MaxData, or whose
// op is undefined, is rejected before any bytes are written.
func (f *Frame) Encode(w io.Writer) error {
	if len(f.Data) > MaxData {
		return errLarge
	}
	if !knownOp(f.Op) {
		return errFrame
	}
	var buf [headerSize]byte
	binary.LittleEndian.PutUint16(buf[0:2], magic)
	buf[2] = byte(f.Op)
	buf[3] = 0 // flags
	binary.LittleEndian.PutUint32(buf[4:8], f.Seq)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(len(f.Data)))
	if _, err := w.Write(buf[:]); err != nil {
		return fmt.Errorf("solera: proto encode header: %w", err)
	}
	if _, err := w.Write(f.Key[:]); err != nil {
		return fmt.Errorf("solera: proto encode key: %w", err)
	}
	if len(f.Data) > 0 {
		if _, err := w.Write(f.Data); err != nil {
			return fmt.Errorf("solera: proto encode data: %w", err)
		}
	}
	return nil
}

// Decode reads a frame from r.
func Decode(r io.Reader) (Frame, error) {
	var f Frame
	var hdr [headerSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return f, errClosed
		}
		return f, fmt.Errorf("solera: proto decode header: %w", err)
	}
	if binary.LittleEndian.Uint16(hdr[0:2]) != magic {
		return f, errMagic
	}
	f.Op = Op(hdr[2])
	if !knownOp(f.Op) {
		return f, errFrame
	}
	f.Seq = binary.LittleEndian.Uint32(hdr[4:8])
	datalen := binary.LittleEndian.Uint32(hdr[8:12])
	if datalen > MaxData {
		return f, errLarge
	}
	if _, err := io.ReadFull(r, f.Key[:]); err != nil {
		return f, errClosed
	}
	if datalen > 0 {
		f.Data = make([]byte, datalen)
		if _, err := io.ReadFull(r, f.Data); err != nil {
			return f, errClosed
		}
	}
	return f, nil
}

// EncodeHandle / DecodeHandle carry a handle in a DATA frame's first 16 bytes.
func EncodeHandle(h Handle) []byte {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[0:8], h.Offset)
	binary.LittleEndian.PutUint32(b[8:12], h.Length)
	binary.LittleEndian.PutUint32(b[12:16], h.Generation)
	return b[:]
}

// DecodeHandle decodes a 16-byte arena handle from its binary form.
func DecodeHandle(b []byte) (Handle, error) {
	if len(b) < 16 {
		return Handle{}, errFrame
	}
	return Handle{
		Offset:     binary.LittleEndian.Uint64(b[0:8]),
		Length:     binary.LittleEndian.Uint32(b[8:12]),
		Generation: binary.LittleEndian.Uint32(b[12:16]),
	}, nil
}
