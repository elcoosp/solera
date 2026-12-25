package policy

import (
	"reflect"
	"testing"

	"pgregory.net/rapid"

	"github.com/elcoosp/solera/internal/trace"
)

// TestPolicyDeterministic is the purity gate for policy: the same operation
// sequence must produce the same demotion candidates every time (no clock, no
// map-order dependence, no global RNG).
func TestPolicyDeterministic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ops := rapid.SliceOfN(rapid.IntRange(0, 4), 5, 40).Draw(t, "ops")
		keys := make([][32]byte, 6)
		for i := range keys {
			keys[i][0] = byte(rapid.Uint8().Draw(t, "key"))
		}
		run := func() [][32]byte {
			p := New()
			var candidates [][32]byte
			for i, op := range ops {
				k := keys[i%len(keys)]
				switch op {
				case 0:
					p.Touch(k, trace.HintLocal)
				case 1:
					p.Touch(k, trace.HintCold)
				case 2:
					p.Pin(k)
				case 3:
					p.Unpin(k)
				case 4:
					candidates = append(candidates, p.DemoteCandidate())
				}
			}
			return candidates
		}
		if a, b := run(), run(); !reflect.DeepEqual(a, b) {
			t.Fatalf("policy is not deterministic: %v vs %v", a, b)
		}
	})
}
