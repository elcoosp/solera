package segment

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"testing"

	"github.com/elcoosp/solera/internal/device"
)

// TestGCIntactAfter10x is the S07 acceptance test: after writing 10x segment
// capacity, GC must keep every live record byte-identical.
func TestGCIntactAfter10x(t *testing.T) {
	maxSeg := int64(256 << 10)
	dev := func() (device.Device, error) { return device.NewMemDevice(int(maxSeg)), nil }
	c := NewCollector(maxSeg, dev)
	rng := rand.New(rand.NewPCG(5, 6))

	const nkeys = 512
	keys := make([][32]byte, nkeys)
	for i := range keys {
		keys[i] = randKeyGC(rng)
	}
	expected := make(map[[32]byte][]byte)
	const blockSize = 64 << 10

	var totalWrites int64
	target := 10 * maxSeg
	for totalWrites < target {
		key := keys[rng.Uint32N(uint32(nkeys))]
		n := int(rng.Uint32N(uint32(blockSize-1)) + 1)
		data := randBytesGC(rng, n)
		if _, err := c.Append(key, data); err != nil {
			t.Fatalf("append: %v", err)
		}
		expected[key] = data
		totalWrites += int64(headerSize) + int64(n)
	}

	amp, err := c.GC()
	if err != nil {
		t.Fatalf("gc: %v", err)
	}
	st := c.Stats()
	if st.Segments < 1 {
		t.Fatalf("expected at least 1 segment after GC, got %d", st.Segments)
	}
	for key, want := range expected {
		got, err := c.Read(key)
		if err != nil {
			t.Fatalf("read %x: %v", key[:4], err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("live data mismatch for key %x", key[:4])
		}
	}
	t.Logf("write amplification after GC: %.3f", amp)
	if amp <= 0 {
		t.Fatalf("expected positive write amplification, got %f", amp)
	}
}

// TestGCEmpty keeps an empty collector from failing GC.
func TestGCEmpty(t *testing.T) {
	c := NewCollector(256<<10, func() (device.Device, error) {
		return device.NewMemDevice(256 << 10), nil
	})
	if _, err := c.GC(); err != nil {
		t.Fatalf("gc empty: %v", err)
	}
}

func randKeyGC(rng *rand.Rand) [32]byte {
	var k [32]byte
	binary.LittleEndian.PutUint64(k[0:8], rng.Uint64())
	binary.LittleEndian.PutUint64(k[8:16], rng.Uint64())
	binary.LittleEndian.PutUint64(k[16:24], rng.Uint64())
	binary.LittleEndian.PutUint64(k[24:32], rng.Uint64())
	return k
}

func randBytesGC(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32N(256))
	}
	return b
}
