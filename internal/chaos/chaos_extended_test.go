package chaos

import (
	"bytes"
	"context"
	"math/rand/v2"
	"testing"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestChaosSeeded500 runs 500 reproducible chaos seeds of mixed Put/Get/
// Delete/Demote under injected read/write failures. No read may ever return
// bytes that differ from the last acknowledged write.
func TestChaosSeeded500(t *testing.T) {
	const (
		seeds    = 500
		opsPer   = 80
		blockSz  = 4096
		nkeys    = 8
		memBytes = 512 << 10
	)
	ctx := context.Background()
	for seed := 0; seed < seeds; seed++ {
		mem := device.NewMemDevice(memBytes)
		cdev := &ChaosDevice{Device: mem, rng: rand.New(rand.NewPCG(uint64(seed), 0xabcdef))}
		cdev.SetFail(0.12, 0.05)
		seg, err := segment.Open(cdev, memBytes)
		if err != nil {
			t.Fatalf("seed %d: open: %v", seed, err)
		}
		m := mover.New(pool.New(blockSz, 32, 4), seg)
		rng := rand.New(rand.NewPCG(uint64(seed), 0x1234567))

		keys := make([][32]byte, nkeys)
		for i := range keys {
			keys[i][0] = byte(i + 1)
		}
		model := make(map[[32]byte][]byte)

		for iter := 0; iter < opsPer; iter++ {
			key := keys[rng.Uint32N(nkeys)]
			switch rng.Uint32N(4) {
			case 0, 1:
				n := int(rng.Uint32N(blockSz-1)) + 1
				data := make([]byte, n)
				for i := range data {
					data[i] = byte(rng.Uint32N(256))
				}
				if err := m.Put(ctx, key, data); err == nil {
					model[key] = data
				}
			case 2:
				if err := m.Delete(ctx, key); err == nil {
					delete(model, key)
				}
			case 3:
				_ = m.DemoteOne(ctx)
			}
			// Verify a model key: a successful Get must return exact bytes.
			h, gerr := m.Get(ctx, key)
			if gerr != nil {
				continue
			}
			got, derr := m.Data(h)
			_ = m.Release(h)
			want, ok := model[key]
			if derr == nil && ok && (len(got) < len(want) || !bytes.Equal(got[:len(want)], want)) {
				t.Fatalf("seed %d iter %d: corrupt read for key %x", seed, iter, key[:4])
			}
		}
	}
}
