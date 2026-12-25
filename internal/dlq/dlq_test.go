package dlq

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/elcoosp/solera/internal/soleraerr"
)

func TestAppendReadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dlq.jsonl")
	q, err := Open(path, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	e := Entry{Key: "aa", Offset: 10, Error: "torn record", Timestamp: time.Unix(1, 0).UTC(), Retries: 2, Payload: Preview([]byte("data")), Source: "gc"}
	if err := q.Append(e); err != nil {
		t.Fatalf("append: %v", err)
	}
	if q.Len() != 1 || q.Bytes() == 0 {
		t.Fatalf("len=%d bytes=%d", q.Len(), q.Bytes())
	}
	got, err := q.ReadAll()
	if err != nil {
		t.Fatalf("readall: %v", err)
	}
	if len(got) != 1 || got[0].Key != e.Key || got[0].Error != e.Error || got[0].Retries != 2 {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	// Reopening sees the durable entries.
	q2, err := Open(path, 1<<20)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if q2.Len() != 1 {
		t.Fatalf("reopened len=%d, want 1", q2.Len())
	}
}

func TestQuotaReturnsDLQFull(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dlq.jsonl")
	q, err := Open(path, 120)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	e := Entry{Timestamp: time.Unix(1, 0).UTC(), Error: "x"}
	if err := q.Append(e); err != nil {
		t.Fatalf("first append: %v", err)
	}
	err = q.Append(e)
	if !errors.Is(err, soleraerr.ErrDLQFull) {
		t.Fatalf("expected ErrDLQFull, got %v", err)
	}
}

func TestAppendRequiresTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dlq.jsonl")
	q, err := Open(path, 1<<20)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := q.Append(Entry{Error: "no ts"}); err == nil {
		t.Fatal("expected error for missing timestamp")
	}
}

func TestRetryPolicy(t *testing.T) {
	calls := 0
	err := Retry(3, func() error {
		calls++
		if calls < 3 {
			return errors.New("transient")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("retry: err=%v calls=%d", err, calls)
	}
	calls = 0
	err = Retry(2, func() error { calls++; return errors.New("always") })
	if err == nil || calls != 2 {
		t.Fatalf("retry exhausted: err=%v calls=%d", err, calls)
	}
}
