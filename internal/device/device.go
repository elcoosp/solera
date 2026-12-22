// Package device abstracts block-level access to the NVMe tier behind a single
// interface. Direct I/O (F_NOCACHE on macOS, O_DIRECT on Linux) is applied at
// open so the page cache cannot silently duplicate cached bytes.
package device

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

var (
	// ErrClosed is returned when an operation is attempted on a closed device.
	ErrClosed = errors.New("solera: device closed")
)

// Device is the byte-addressable block device. Reads/writes are at absolute
// offsets. Implementations must honor Align() for direct-I/O paths.
type Device interface {
	ReadAt(buf []byte, off int64) (int, error)
	WriteAt(buf []byte, off int64) (int, error)
	Sync() error
	Close() error
	Size() (int64, error)
	Align() int
}

// OSDevice wraps an OS file. direct requests direct I/O where the platform
// supports it.
type OSDevice struct {
	mu     sync.Mutex
	file   *os.File
	align  int
	closed bool
	direct bool // whether direct I/O is enabled (alignment required)
}

// Open opens path as a Device. direct requests direct I/O where the platform
// supports it.
func Open(path string, direct bool) (*OSDevice, error) {
	var f *os.File
	var err error
	if direct {
		f, err = openDirect(path)
	} else {
		f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	}
	if err != nil {
		return nil, fmt.Errorf("solera: open device %s: %w", path, err)
	}
	align := defaultAlign()
	if !direct {
		align = 1 // no alignment requirement for buffered I/O
	}
	d := &OSDevice{file: f, align: align, direct: direct}
	return d, nil
}

// ReadAt reads from the OS device at the given offset.
func (d *OSDevice) ReadAt(buf []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, ErrClosed
	}
	if d.direct && (off%int64(d.align) != 0 || len(buf)%d.align != 0) {
		return 0, errors.New("solera: unaligned direct I/O")
	}
	n, err := d.file.ReadAt(buf, off)
	if err != nil {
		return 0, fmt.Errorf("solera: read at %d: %w", off, err)
	}
	return n, nil
}

// WriteAt writes to the OS device at the given offset.
func (d *OSDevice) WriteAt(buf []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, ErrClosed
	}
	if d.direct && (off%int64(d.align) != 0 || len(buf)%d.align != 0) {
		return 0, errors.New("solera: unaligned direct I/O")
	}
	n, err := d.file.WriteAt(buf, off)
	if err != nil {
		return 0, fmt.Errorf("solera: write at %d: %w", off, err)
	}
	return n, nil
}

// Sync flushes the OS device to stable storage.
func (d *OSDevice) Sync() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return ErrClosed
	}
	if err := d.file.Sync(); err != nil {
		return fmt.Errorf("solera: sync device: %w", err)
	}
	return nil
}

// Close closes the OS device.
func (d *OSDevice) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	if err := d.file.Close(); err != nil {
		return fmt.Errorf("solera: close device: %w", err)
	}
	return nil
}

// Size returns the OS device size in bytes.
func (d *OSDevice) Size() (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, ErrClosed
	}
	fi, err := d.file.Stat()
	if err != nil {
		return 0, fmt.Errorf("solera: stat device: %w", err)
	}
	return fi.Size(), nil
}

// Align returns the required I/O alignment for the OS device.
func (d *OSDevice) Align() int {
	return d.align
}

// MemDevice is an in-memory Device for tests and for the v1 empty restart.
type MemDevice struct {
	mu    sync.Mutex
	buf   []byte
	used  int64 // high-water mark of written bytes
	align int

	maxCapacity int64 // hard cap on buffer growth (0 = unlimited)
}

// NewMemDevice creates an in-memory device with the given capacity in bytes.
func NewMemDevice(capacity int) *MemDevice {
	return &MemDevice{buf: make([]byte, capacity), align: defaultAlign(), maxCapacity: int64(capacity)}
}

// SetMaxCapacity sets a hard cap on buffer growth. 0 means unlimited.
func (d *MemDevice) SetMaxCapacity(maxCap int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.maxCapacity = maxCap
}

// ReadAt reads from the in-memory device at the given offset.
func (d *MemDevice) ReadAt(buf []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if off < 0 || off >= d.used {
		return 0, io.EOF
	}
	n := copy(buf, d.buf[off:d.used])
	if n < len(buf) {
		return n, io.EOF
	}
	return n, nil
}

// WriteAt writes to the in-memory device at the given offset.
func (d *MemDevice) WriteAt(buf []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if off < 0 || off > int64(len(d.buf)) {
		return 0, errors.New("solera: write out of bounds")
	}
	if off+int64(len(buf)) > int64(len(d.buf)) {
		// Grow to accommodate.
		if d.maxCapacity > 0 && off+int64(len(buf)) > d.maxCapacity {
			return 0, errors.New("solera: device capacity exceeded")
		}
		newBuf := make([]byte, off+int64(len(buf)))
		copy(newBuf, d.buf)
		d.buf = newBuf
	}
	n := copy(d.buf[off:], buf)
	if off+int64(n) > d.used {
		d.used = off + int64(n)
	}
	return n, nil
}

// Sync is a no-op for the in-memory device.
func (d *MemDevice) Sync() error { return nil }

// Close is a no-op for the in-memory device.
func (d *MemDevice) Close() error { return nil }

// Size returns the number of bytes written to the in-memory device.
func (d *MemDevice) Size() (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.used, nil
}

// Align returns the required I/O alignment for the in-memory device.
func (d *MemDevice) Align() int { return d.align }
