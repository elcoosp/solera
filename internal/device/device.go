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
	"syscall"
)

var (
	// ErrClosed is returned when an operation is attempted on a closed device.
	ErrClosed = errors.New("solera: device closed")
	// ErrNoSpace is returned when the device is out of capacity (ENOSPC).
	ErrNoSpace = errors.New("solera: device out of space")
	// ErrIO is returned for a hardware I/O error (EIO).
	ErrIO = errors.New("solera: device I/O error")
	// ErrShortWrite is returned when a write does not consume the whole buffer.
	ErrShortWrite = errors.New("solera: short write")
	// ErrDirectUnsupported is returned when direct I/O is requested on a
	// platform that cannot provide it.
	ErrDirectUnsupported = errors.New("solera: direct I/O unsupported on this platform")
)

// classify maps OS errors onto the typed sentinels callers branch on.
func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return fmt.Errorf("%w: %w", ErrNoSpace, err)
	case errors.Is(err, syscall.EIO), errors.Is(err, syscall.ENXIO), errors.Is(err, syscall.EBADF):
		return fmt.Errorf("%w: %w", ErrIO, err)
	default:
		return err
	}
}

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
	mu        sync.Mutex
	file      *os.File
	align     int
	closed    bool
	direct    bool   // whether direct I/O is enabled
	bounce    []byte // reusable aligned staging buffer for unaligned I/O
	bounceRaw []byte
}

// Open opens path as a Device. direct requests direct I/O where the platform
// supports it; on a platform without direct I/O, direct=true fails loudly with
// ErrDirectUnsupported.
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
	d := &OSDevice{file: f, align: defaultAlign(), direct: direct}
	if !direct {
		d.align = 1 // no alignment requirement for buffered I/O
	}
	if fi, statErr := f.Stat(); statErr == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Blksize > 0 {
			d.align = int(st.Blksize)
		}
	}
	return d, nil
}

// alignUp rounds v up to a multiple of align.
func alignUp(v, align int64) int64 {
	if align <= 1 {
		return v
	}
	rem := v % align
	if rem == 0 {
		return v
	}
	return v + align - rem
}

// staging returns an aligned buffer of at least n bytes, reused across calls.
func (d *OSDevice) staging(n int) ([]byte, error) {
	if cap(d.bounce) < n {
		raw, buf, err := allocAligned(n)
		if err != nil {
			return nil, err
		}
		d.freeStaging()
		d.bounceRaw, d.bounce = raw, buf
	}
	return d.bounce[:n], nil
}

func (d *OSDevice) freeStaging() {
	if d.bounceRaw != nil {
		freeAligned(d.bounceRaw)
		d.bounceRaw, d.bounce = nil, nil
	}
}

// ReadAt reads from the OS device at the given offset. Unaligned reads on a
// direct device are served through an aligned bounce buffer so callers are not
// constrained by the device's alignment.
func (d *OSDevice) ReadAt(buf []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, ErrClosed
	}
	if off < 0 {
		return 0, fmt.Errorf("solera: read at negative offset %d: %w", off, ErrIO)
	}
	if !d.direct || (off%int64(d.align) == 0 && len(buf)%d.align == 0) {
		n, err := d.file.ReadAt(buf, off)
		if err != nil && !errors.Is(err, io.EOF) {
			return n, fmt.Errorf("solera: read at %d: %w", off, classify(err))
		}
		if n < len(buf) && err == nil {
			err = io.ErrUnexpectedEOF
		}
		if err != nil && n == 0 {
			return 0, fmt.Errorf("solera: read at %d: %w", off, err)
		}
		return n, err
	}
	lo := off - off%int64(d.align)
	hi := alignUp(off+int64(len(buf)), int64(d.align))
	stage, err := d.staging(int(hi - lo))
	if err != nil {
		return 0, fmt.Errorf("solera: read staging: %w", err)
	}
	if _, err := d.file.ReadAt(stage, lo); err != nil && !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("solera: bounce read at %d: %w", lo, classify(err))
	}
	return copy(buf, stage[off-lo:]), nil
}

// WriteAt writes to the OS device at the given offset. Unaligned writes on a
// direct device are served through an aligned read-modify-write bounce buffer.
func (d *OSDevice) WriteAt(buf []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, ErrClosed
	}
	if off < 0 {
		return 0, fmt.Errorf("solera: write at negative offset %d: %w", off, ErrIO)
	}
	if !d.direct || (off%int64(d.align) == 0 && len(buf)%d.align == 0) {
		n, err := d.file.WriteAt(buf, off)
		if err != nil {
			return n, fmt.Errorf("solera: write at %d: %w", off, classify(err))
		}
		if n != len(buf) {
			return n, fmt.Errorf("solera: write at %d wrote %d of %d: %w", off, n, len(buf), ErrShortWrite)
		}
		return n, nil
	}
	lo := off - off%int64(d.align)
	hi := alignUp(off+int64(len(buf)), int64(d.align))
	stage, err := d.staging(int(hi - lo))
	if err != nil {
		return 0, fmt.Errorf("solera: write staging: %w", err)
	}
	// Preserve the bytes around the requested range.
	if _, err := d.file.ReadAt(stage, lo); err != nil && !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("solera: bounce read at %d: %w", lo, classify(err))
	}
	copy(stage[off-lo:], buf)
	if _, err := d.file.WriteAt(stage, lo); err != nil {
		return 0, fmt.Errorf("solera: bounce write at %d: %w", lo, classify(err))
	}
	return len(buf), nil
}

// Sync flushes the OS device to stable storage.
func (d *OSDevice) Sync() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return ErrClosed
	}
	if err := d.file.Sync(); err != nil {
		return fmt.Errorf("solera: sync device: %w", classify(err))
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
	d.freeStaging()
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
		return 0, fmt.Errorf("solera: stat device: %w", classify(err))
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

// WriteAt writes to the in-memory device at the given offset. Exceeding the
// hard capacity returns ErrNoSpace.
func (d *MemDevice) WriteAt(buf []byte, off int64) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if off < 0 {
		return 0, fmt.Errorf("solera: write at negative offset %d: %w", off, ErrIO)
	}
	if off+int64(len(buf)) > int64(len(d.buf)) {
		if d.maxCapacity > 0 && off+int64(len(buf)) > d.maxCapacity {
			return 0, fmt.Errorf("solera: write at %d beyond capacity %d: %w", off, d.maxCapacity, ErrNoSpace)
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
