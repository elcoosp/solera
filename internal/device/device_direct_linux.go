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
		return nil, fmt.Errorf("solera: open direct %s: %w", path, classify(err))
	}
	return f, nil
}

func defaultAlign() int {
	return 512
}

// allocAligned returns page-aligned memory via mmap. The first return value is
// the original mapping passed to freeAligned; the second is the usable slice.
// Page alignment satisfies both 512 and 4096-byte logical block sizes, which
// O_DIRECT requires for the buffer address.
func allocAligned(n int) (raw, buf []byte, err error) {
	page := os.Getpagesize()
	size := (n + page - 1) / page * page
	raw, err = syscall.Mmap(-1, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		return nil, nil, fmt.Errorf("solera: mmap aligned buffer: %w", err)
	}
	return raw, raw[:n], nil
}

func freeAligned(raw []byte) {
	_ = syscall.Munmap(raw)
}
