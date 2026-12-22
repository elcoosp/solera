package pool

import (
	"context"
	"errors"
	"testing"
)

func BenchmarkPut(b *testing.B) {
	p := New(64<<10, 1024, 8)
	key := Key{1: 0x1}
	data := make([]byte, 64<<10)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := p.Put(ctx, key, data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGetHit(b *testing.B) {
	p := New(64<<10, 1024, 8)
	key := Key{1: 0x1}
	data := make([]byte, 64<<10)
	ctx := context.Background()
	if err := p.Put(ctx, key, data); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h, err := p.Get(ctx, key)
		if err != nil {
			b.Fatal(err)
		}
		if err := p.Release(h); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGetMiss(b *testing.B) {
	p := New(64<<10, 1024, 8)
	key := Key{1: 0x1}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := p.Get(ctx, key)
		if !errors.Is(err, ErrNotFound) {
			b.Fatalf("expected ErrNotFound, got %v", err)
		}
	}
}

func BenchmarkRelease(b *testing.B) {
	p := New(64<<10, 1024, 8)
	key := Key{1: 0x1}
	data := make([]byte, 64<<10)
	ctx := context.Background()
	if err := p.Put(ctx, key, data); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h, err := p.Get(ctx, key)
		if err != nil {
			b.Fatal(err)
		}
		if err := p.Release(h); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDelete(b *testing.B) {
	p := New(64<<10, 1024, 8)
	key := Key{1: 0x1}
	data := make([]byte, 64<<10)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := p.Put(ctx, key, data); err != nil {
			b.Fatal(err)
		}
		if err := p.Delete(ctx, key); err != nil {
			b.Fatal(err)
		}
	}
}
