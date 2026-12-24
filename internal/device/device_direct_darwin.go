//go:build darwin

package device

import (
	"fmt"
	"os"
	"syscall"
)

func openDirect(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("solera: open direct %s: %w", path, classify(err))
	}
	// Enable F_NOCACHE to bypass the page cache on macOS. F_NOCACHE has no
	// buffer or length alignment requirement, unlike Linux O_DIRECT.
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), uintptr(syscall.F_NOCACHE), 1); errno != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("solera: fcntl F_NOCACHE: %w", errno)
	}
	return f, nil
}

func defaultAlign() int {
	return 4096
}

// allocAligned returns a plain heap buffer: F_NOCACHE does not require aligned
// memory. The signature matches the Linux implementation.
func allocAligned(n int) (raw, buf []byte, err error) {
	b := make([]byte, n)
	return b, b, nil
}

func freeAligned(_ []byte) {}
