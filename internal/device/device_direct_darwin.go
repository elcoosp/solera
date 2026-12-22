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
		return nil, fmt.Errorf("solera: open direct %s: %w", path, err)
	}
	// Enable F_NOCACHE to bypass the page cache on macOS.
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), uintptr(syscall.F_NOCACHE), 1); errno != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("solera: fcntl F_NOCACHE: %w", errno)
	}
	return f, nil
}

func defaultAlign() int {
	return 4096
}
