//go:build !darwin && !linux

package main

import (
	"errors"
	"net"
)

// authorizePeer is unavailable on this platform: peer credentials cannot be
// checked, so the server refuses connections rather than accepting them
// unauthenticated.
func authorizePeer(net.Conn) error {
	return errors.New("solera: peer credential authorization unsupported on this platform")
}
