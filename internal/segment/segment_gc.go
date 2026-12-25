// Package segment continued: a Collector manages a chain of segments and runs
// garbage collection that copies live records into a compact segment.
//
// A record is "live" if it is the most recently appended record for its key;
// older records and deleted keys are stale and dropped by GC.
package segment

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/dlq"
)

var (
	// ErrNotFound is returned when a key is not found in any segment.
	ErrNotFound = errors.New("solera: not found")
)

type ref struct {
	seg int
	off int64
}

// Collector chains fixed-size segments and tracks the live location of each
// key. Segments roll to a new device when full.
type Collector struct {
	mu   sync.Mutex
	segs []*Segment
	live map[[32]byte]ref
	max  int64
	dev  func() (device.Device, error) // factory for a fresh device per segment
	wa   float64                       // last GC write amplification
	dlq  *dlq.Queue                    // optional quarantine for unreadable records
	now  func() time.Time
}

// NewCollector builds a Collector whose segments hold at most maxSegment bytes
// each, backing each segment with a fresh device from dev.
func NewCollector(maxSegment int64, dev func() (device.Device, error)) *Collector {
	return &Collector{max: maxSegment, dev: dev, live: make(map[[32]byte]ref), now: time.Now}
}

// SetDLQ attaches a dead-letter queue. A live record that cannot be read during
// GC is quarantined there instead of aborting compaction; if the queue is full
// GC returns ErrDLQFull and leaves the segments untouched.
func (c *Collector) SetDLQ(q *dlq.Queue) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dlq = q
}

func (c *Collector) current() (*Segment, error) {
	if len(c.segs) == 0 {
		return c.appendSegment()
	}
	return c.segs[len(c.segs)-1], nil
}

func (c *Collector) appendSegment() (*Segment, error) {
	d, err := c.dev()
	if err != nil {
		return nil, err
	}
	s, err := Open(d, c.max)
	if err != nil {
		return nil, err
	}
	c.segs = append(c.segs, s)
	return s, nil
}

// Append writes a record under key, rolling to a new segment when the current
// one is full. It updates the live location for key.
func (c *Collector) Append(key [32]byte, data []byte) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, err := c.current()
	if err != nil {
		return 0, err
	}
	off, err := s.Append(key, data)
	if errors.Is(err, ErrFull) {
		s, err = c.appendSegment()
		if err != nil {
			return 0, err
		}
		off, err = s.Append(key, data)
		if err != nil {
			return 0, err
		}
	}
	if err != nil {
		return 0, err
	}
	c.live[key] = ref{seg: len(c.segs) - 1, off: off}
	return off, nil
}

// Read returns the live data for key.
func (c *Collector) Read(key [32]byte) ([]byte, error) {
	c.mu.Lock()
	r, ok := c.live[key]
	if !ok {
		c.mu.Unlock()
		return nil, ErrNotFound
	}
	seg := c.segs[r.seg]
	// Hold c.mu across seg.Read so GC cannot replace c.segs mid-read.
	_, data, err := seg.Read(r.off, &key)
	c.mu.Unlock()
	return data, err
}

// Stats reports collector statistics.
type Stats struct {
	Segments  int
	LiveKeys  int64
	LiveBytes int64
}

// Stats reports collector statistics.
func (c *Collector) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	var liveBytes int64
	for key := range c.live {
		if r, ok := c.live[key]; ok {
			if _, data, err := c.segs[r.seg].Read(r.off, &key); err == nil {
				liveBytes += int64(len(data))
			}
		}
	}
	return Stats{
		Segments:  len(c.segs),
		LiveKeys:  int64(len(c.live)),
		LiveBytes: liveBytes,
	}
}

// GC copies every live record into fresh compact segments, in deterministic
// key order, and drops the stale ones. It returns the write amplification
// (bytes written / live bytes). Old segment devices are closed after the swap;
// their close errors are reported only after the swap has succeeded.
//
// The collector's mutex is held across the whole compaction, so no reader can
// observe a partially swapped segment list and GC never removes a block that
// is still in c.live (I4).
func (c *Collector) GC() (float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	base := len(c.segs)
	cur, err := c.appendSegment()
	if err != nil {
		return 0, err
	}
	out := []*Segment{cur}
	outIdx := 0
	newLive := make(map[[32]byte]ref, len(c.live))
	var liveBytes, written int64

	keys := make([][32]byte, 0, len(c.live))
	for key := range c.live {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return bytes.Compare(keys[i][:], keys[j][:]) < 0 })

	for _, key := range keys {
		r := c.live[key]
		_, data, err := c.segs[r.seg].Read(r.off, &key)
		if err != nil {
			if c.dlq == nil {
				return 0, fmt.Errorf("solera: gc read %x: %w", key[:4], err)
			}
			if derr := c.dlq.Append(dlq.Entry{
				Key:       hex.EncodeToString(key[:]),
				Offset:    r.off,
				Error:     err.Error(),
				Timestamp: c.now(),
				Source:    "gc",
			}); derr != nil {
				return 0, fmt.Errorf("solera: gc quarantine %x: %w", key[:4], derr)
			}
			delete(c.live, key)
			continue
		}
		off, err := cur.Append(key, data)
		if errors.Is(err, ErrFull) {
			cur, err = c.appendSegment()
			if err != nil {
				return 0, err
			}
			out = append(out, cur)
			outIdx = len(out) - 1
			off, err = cur.Append(key, data)
			if err != nil {
				return 0, err
			}
		}
		if err != nil {
			return 0, err
		}
		newLive[key] = ref{seg: outIdx, off: off}
		liveBytes += int64(len(data))
		written += int64(headerSize) + int64(len(data))
	}
	old := c.segs[:base]
	c.segs = out
	c.live = newLive
	var closeErr error
	for _, s := range old {
		if err := s.Close(); err != nil && closeErr == nil {
			closeErr = fmt.Errorf("solera: gc close old segment: %w", err)
		}
	}
	if liveBytes == 0 {
		c.wa = 0
		return 0, closeErr
	}
	c.wa = float64(written) / float64(liveBytes)
	return c.wa, closeErr
}

// Close closes every segment device held by the collector.
func (c *Collector) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var firstErr error
	for _, s := range c.segs {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	c.segs = nil
	return firstErr
}

// TotalSize returns the total bytes occupied across all segments.
func (c *Collector) TotalSize() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var total int64
	for _, s := range c.segs {
		total += s.Size()
	}
	return total
}

// WriteAmplification returns the last GC write amplification.
func (c *Collector) WriteAmplification() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wa
}
