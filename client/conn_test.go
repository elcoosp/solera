package client

import (
	"context"
	"net"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestGetTimeoutDoesNotLeakReader: a Get that times out must not leave a
// goroutine blocked on the socket. Filed red at SO-P0-01 (docs/AUDIT.md H07):
// readResponse spawns a reader goroutine per call; on ctx cancellation it
// abandons the goroutine, which stays blocked in proto.Decode forever.
func TestGetTimeoutDoesNotLeakReader(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }()

	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			accepted <- c
		}
	}()

	c, err := Dial(sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	serverConn := <-accepted
	defer func() { _ = serverConn.Close() }()

	before := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := c.Get(ctx, [32]byte{1}); err == nil {
		t.Fatal("expected timeout error from silent server")
	}
	time.Sleep(100 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("goroutine leaked after timed-out Get: before=%d after=%d", before, after)
	}
}
