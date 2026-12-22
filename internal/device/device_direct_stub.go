//go:build !darwin && !linux

package device

import (
	"os"
)

func openDirect(path string) (*os.File, error) {
	// Direct I/O not supported on this platform; fall back to buffered I/O.
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

func defaultAlign() int {
	return 4096
}
