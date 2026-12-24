package mover

import (
	"bytes"
	"context"
	"testing"

	"pgregory.net/rapid"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// TestExclusiveModel drives random Put/Get/Delete/Demote sequences against a
// reference model and checks I1 after every step: each live key has exactly one
// authoritative tier, the DRAM tier holds exactly one arena block per
// DRAM-resident key (no duplicate copies), and the NVMe tier can serve every
// NVMe-resident key byte-for-byte.
func TestExclusiveModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dev := device.NewMemDevice(8 << 20)
		seg, err := segment.Open(dev, 8<<20)
		if err != nil {
			t.Fatalf("open segment: %v", err)
		}
		p := pool.New(4096, 64, 4)
		m := New(p, seg)
		ctx := context.Background()

		const nkeys = 8
		keys := make([][32]byte, nkeys)
		for i := range keys {
			keys[i][0] = byte(i + 1)
		}
		model := make(map[[32]byte][]byte)

		steps := int(rapid.Uint32Range(20, 120).Draw(t, "steps"))
		for s := 0; s < steps; s++ {
			key := keys[rapid.Uint32Range(0, nkeys-1).Draw(t, "key")]
			switch rapid.Uint32Range(0, 4).Draw(t, "op") {
			case 0, 1: // Put (new content only; ErrExists on conflicting re-put)
				n := int(rapid.Uint32Range(1, 512).Draw(t, "len"))
				data := make([]byte, n)
				for i := range data {
					data[i] = byte(rapid.Uint32Range(0, 255).Draw(t, "byte"))
				}
				err := m.Put(ctx, key, data)
				if err == nil {
					model[key] = data
				} else if _, was := model[key]; !was {
					t.Fatalf("put of new key failed: %v", err)
				}
			case 2: // Get + verify + Release
				h, err := m.Get(ctx, key)
				want, live := model[key]
				if !live {
					if err == nil {
						t.Fatalf("Get returned a block for a deleted/absent key")
					}
					continue
				}
				if err != nil {
					t.Fatalf("Get of live key failed: %v", err)
				}
				got, derr := m.Data(h)
				if derr != nil {
					t.Fatalf("Data: %v", derr)
				}
				if !bytes.Equal(got[:len(want)], want) {
					t.Fatalf("Get data mismatch")
				}
				if rerr := m.Release(h); rerr != nil {
					t.Fatalf("Release: %v", rerr)
				}
			case 3: // Delete
				err := m.Delete(ctx, key)
				_, live := model[key]
				if live && err != nil {
					t.Fatalf("Delete of live unpinned key failed: %v", err)
				}
				if err == nil {
					delete(model, key)
				}
			case 4: // Demote one
				_ = m.DemoteOne(ctx)
			}
			verifyExclusive(t, m, p, model)
		}
	})
}

// verifyExclusive checks I1 for every key in the model.
type fataler interface {
	Fatalf(format string, args ...any)
}

func verifyExclusive(t fataler, m *Mover, p *pool.Pool, model map[[32]byte][]byte) {
	m.mu.Lock()
	dramKeys := 0
	type check struct {
		key  [32]byte
		tier Residency
		meta blockMeta
	}
	checks := make([]check, 0, len(model))
	for key := range model {
		b := m.meta[key]
		if b == nil {
			m.mu.Unlock()
			t.Fatalf("live key missing from mover metadata")
		}
		if b.tier != ResDRAM && b.tier != ResNVME && b.tier != ResBoth {
			m.mu.Unlock()
			t.Fatalf("key has no tier (ResFree)")
		}
		if b.tier == ResDRAM || b.tier == ResBoth {
			dramKeys++
		}
		checks = append(checks, check{key: key, tier: b.tier, meta: *b})
	}
	m.mu.Unlock()

	// Exactly one arena block per DRAM-resident key: no duplicate DRAM copies
	// and no leaked blocks for NVMe-only or deleted keys.
	if got := p.Stats().Allocated; int(got) != dramKeys {
		t.Fatalf("pool holds %d arena blocks for %d DRAM-resident keys", got, dramKeys)
	}
	for _, c := range checks {
		want := model[c.key]
		switch c.tier {
		case ResDRAM, ResBoth:
			h := c.meta.dram
			data, err := m.Data(h)
			if err != nil {
				t.Fatalf("DRAM tier unreadable for key: %v", err)
			}
			if !bytes.Equal(data[:len(want)], want) || !isZero(data[len(want):]) {
				t.Fatalf("DRAM tier bytes differ from model")
			}
		case ResNVME:
			_, got, err := m.seg.Read(c.meta.nvme, &c.key)
			if err != nil {
				t.Fatalf("NVMe tier unreadable for key: %v", err)
			}
			if len(got) < len(want) || !bytes.Equal(got[:len(want)], want) || !isZero(got[len(want):]) {
				t.Fatalf("NVMe tier bytes differ from model")
			}
		case ResFree:
			t.Fatalf("live key has no tier")
		}
	}
}
