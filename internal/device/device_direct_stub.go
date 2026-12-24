//go:build !darwin && !linux

package device

import (
	"fmt"
	"os"
)

// openDirect fails loudly: this platform has no page-cache bypass, and a silent
// fallback would violate the single-copy DRAM invariant (H04).
func openDirect(path string) (*os.File, error) {
	return nil, fmt.Errorf("solera: open direct %s: %w", path, ErrDirectUnsupported)
}

func defaultAlign() int {
	return 4096
}

func allocAligned(n int) (raw, buf []byte, err error) {
	b := make([]byte, n)
	return b, b, nil
}

func freeAligned(_ []byte) {}
