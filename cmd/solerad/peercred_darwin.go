//go:build darwin

package main

import (
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// authorizePeer accepts a UDS connection only from the server's own UID.
// macOS exposes peer credentials through getsockopt(LOCAL_PEERCRED), which the
// standard syscall package does not wrap, hence golang.org/x/sys/unix.
func authorizePeer(c net.Conn) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return errors.New("solera: not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return fmt.Errorf("solera: syscall conn: %w", err)
	}
	var cred *unix.Xucred
	var credErr error
	if cerr := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); cerr != nil {
		return fmt.Errorf("solera: peer cred control: %w", cerr)
	}
	if credErr != nil {
		return fmt.Errorf("solera: LOCAL_PEERCRED: %w", credErr)
	}
	if int(cred.Uid) != os.Getuid() {
		return fmt.Errorf("solera: unauthorized peer uid %d (want %d)", cred.Uid, os.Getuid())
	}
	return nil
}
