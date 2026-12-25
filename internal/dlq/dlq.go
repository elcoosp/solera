// Package dlq implements a bounded, durable dead-letter queue for records the
// engine refuses to apply: corrupt log records found during replay or GC.
//
// Each entry is one JSON line appended with fsync and carries the original
// key, the log offset, the error, the timestamp, the retry count and a bounded
// payload preview. The queue has a hard byte quota; when appending would
// exceed it the caller receives soleraerr.ErrDLQFull and must drain the queue.
// Nothing is dropped silently: an entry is either durably written or the
// caller is told it was not.
package dlq

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/elcoosp/solera/internal/soleraerr"
)

// MaxPayloadPreview bounds the payload preview stored in an entry.
const MaxPayloadPreview = 256

// Entry is one dead-letter record.
type Entry struct {
	Key       string    `json:"key"`
	Offset    int64     `json:"offset"`
	Error     string    `json:"error"`
	Timestamp time.Time `json:"timestamp"`
	Retries   int       `json:"retries"`
	Payload   string    `json:"payload,omitempty"`
	Source    string    `json:"source"`
}

// Queue is an append-only bounded file of dead-letter entries.
type Queue struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	size     int64
	count    uint64
}

// Open opens or creates the queue file at path with a byte quota.
func Open(path string, maxBytes int64) (*Queue, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("solera: open dlq %s: %w", path, err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("solera: stat dlq %s: %w", path, err)
	}
	q := &Queue{path: path, maxBytes: maxBytes, size: fi.Size()}
	if n, err := countLines(f); err == nil {
		q.count = n
	}
	_ = f.Close()
	return q, nil
}

func countLines(f *os.File) (uint64, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return 0, fmt.Errorf("solera: dlq seek: %w", err)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var n uint64
	for sc.Scan() {
		if len(sc.Bytes()) > 0 {
			n++
		}
	}
	if err := sc.Err(); err != nil {
		return 0, fmt.Errorf("solera: dlq scan: %w", err)
	}
	return n, nil
}

// Append durably writes one entry. It returns soleraerr.ErrDLQFull when the
// quota would be exceeded.
func (q *Queue) Append(e Entry) error {
	if e.Timestamp.IsZero() {
		return errors.New("solera: dlq entry requires a timestamp")
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("solera: dlq encode: %w", err)
	}
	line = append(line, '\n')
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.maxBytes > 0 && q.size+int64(len(line)) > q.maxBytes {
		return fmt.Errorf("solera: dlq at %d/%d bytes: %w", q.size, q.maxBytes, soleraerr.ErrDLQFull)
	}
	f, err := os.OpenFile(q.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("solera: open dlq for append: %w", err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("solera: dlq write: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("solera: dlq fsync: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("solera: dlq close: %w", err)
	}
	q.size += int64(len(line))
	q.count++
	return nil
}

// Retry runs fn up to attempts times before returning the last error, so a
// transient failure is retried before a record is quarantined.
func Retry(attempts int, fn func() error) error {
	if attempts < 1 {
		attempts = 1
	}
	var err error
	for i := 0; i < attempts; i++ {
		if err = fn(); err == nil {
			return nil
		}
	}
	return err
}

// ReadAll returns every entry in append order.
func (q *Queue) ReadAll() ([]Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	f, err := os.Open(q.path)
	if err != nil {
		return nil, fmt.Errorf("solera: open dlq: %w", err)
	}
	defer func() { _ = f.Close() }()
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("solera: dlq entry corrupt: %w", err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("solera: dlq scan: %w", err)
	}
	return out, nil
}

// Len returns the number of queued entries.
func (q *Queue) Len() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.count
}

// Bytes returns the current file size.
func (q *Queue) Bytes() int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.size
}

// Preview returns a bounded hex preview of a payload.
func Preview(data []byte) string {
	if len(data) > MaxPayloadPreview {
		data = data[:MaxPayloadPreview]
	}
	return hex.EncodeToString(data)
}
