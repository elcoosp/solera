//go:build linux

package device

import (
	"os"
	"syscall"
)

func openDirect(path string) (*os.File, error) {
	// O_DIRECT bypasses the page cache on Linux.
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_DIRECT, 0o600)
}

func defaultAlign() int {
	return 512
}
