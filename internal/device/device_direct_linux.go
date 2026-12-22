//go:build linux

package device

import (
	"fmt"
	"os"
	"syscall"
)

func openDirect(path string) (*os.File, error) {
	// O_DIRECT bypasses the page cache on Linux.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_DIRECT, 0o600)
	if err != nil {
		return nil, fmt.Errorf("solera: open direct %s: %w", path, err)
	}
	return f, nil
}

func defaultAlign() int {
	return 512
}
