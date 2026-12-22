package pool

import (
	"context"
	"errors"
	"testing"

	"pgregory.net/rapid"
)

// TestPoolPutGetRoundTrip is a property-based test: for any key and data that
// fits in a block, Put followed by Get must return the exact same bytes.
func TestPoolPutGetRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := New(64<<10, 256, 4)
		ctx := context.Background()

		key := rapidKey(t)
		n := int(rapid.Uint32Range(1, 64<<10).Draw(t, "data-len"))
		data := rapidBytes(t, n)

		if err := p.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		h, err := p.Get(ctx, key)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		got, err := p.arena.Slice(h)
		if err != nil {
			t.Fatalf("slice: %v", err)
		}
		if err := p.Release(h); err != nil {
			t.Fatalf("release: %v", err)
		}
		if len(got) < len(data) || !bytesEqual(got[:len(data)], data) {
			t.Fatalf("get returned different bytes: want %d got %d", len(data), len(got))
		}
	})
}

// TestPoolGetAfterRelease: after Get+Release, Get must still return the data.
func TestPoolGetAfterRelease(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := New(64<<10, 256, 4)
		ctx := context.Background()

		key := rapidKey(t)
		data := rapidBytes(t, 64<<10)

		if err := p.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		h1, err := p.Get(ctx, key)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if err := p.Release(h1); err != nil {
			t.Fatalf("release: %v", err)
		}
		h2, err := p.Get(ctx, key)
		if err != nil {
			t.Fatalf("get after release: %v", err)
		}
		got, err := p.arena.Slice(h2)
		if err != nil {
			t.Fatalf("slice: %v", err)
		}
		if err := p.Release(h2); err != nil {
			t.Fatalf("release: %v", err)
		}
		if len(got) < len(data) || !bytesEqual(got[:len(data)], data) {
			t.Fatalf("get after release returned different bytes")
		}
	})
}

// TestPoolDeletePinnedBusy: deleting a pinned block returns ErrBusy.
func TestPoolDeletePinnedBusy(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := New(64<<10, 256, 4)
		ctx := context.Background()

		key := rapidKey(t)
		data := rapidBytes(t, 64<<10)

		if err := p.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		h, err := p.Get(ctx, key) // pin
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if err := p.Delete(ctx, key); !errors.Is(err, ErrBusy) {
			t.Fatalf("expected ErrBusy for pinned delete, got %v", err)
		}
		if err := p.Release(h); err != nil {
			t.Fatalf("release: %v", err)
		}
	})
}

// TestPoolDeleteThenNotFound: after Delete, Get returns ErrNotFound.
func TestPoolDeleteThenNotFound(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p := New(64<<10, 256, 4)
		ctx := context.Background()

		key := rapidKey(t)
		data := rapidBytes(t, 64<<10)

		if err := p.Put(ctx, key, data); err != nil {
			t.Fatalf("put: %v", err)
		}
		if err := p.Delete(ctx, key); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if _, err := p.Get(ctx, key); !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound after delete, got %v", err)
		}
	})
}

func rapidKey(t *rapid.T) Key {
	var k Key
	for i := range k {
		k[i] = byte(rapid.Uint8Range(0, 255).Draw(t, "key-byte"))
	}
	return k
}

func rapidBytes(t *rapid.T, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rapid.Uint8Range(0, 255).Draw(t, "data-byte"))
	}
	return b
}
