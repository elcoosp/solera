package client

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"

	"github.com/elcoosp/solera/internal/proto"
)

// shortSockPath keeps the UDS path under the 104-byte sun_path limit.
func shortSockPath(t *testing.T, name string) string {
	t.Helper()
	p := fmt.Sprintf("/tmp/solera-%s-%d.sock", name, os.Getpid())
	t.Cleanup(func() { _ = os.Remove(p) })
	return p
}

// TestConcurrentRequestsSerialized fires concurrent Put calls over one Conn and
// verifies the server decodes every frame intact (sequence routing plus write
// serialization).
func TestConcurrentRequestsSerialized(t *testing.T) {
	sock := shortSockPath(t, "srv1")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }()

	const n = 32
	go func() {
		sc, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = sc.Close() }()
		for i := 0; i < n; i++ {
			f, err := proto.Decode(sc)
			if err != nil {
				return
			}
			if err := (&proto.Frame{Op: proto.OpOK, Seq: f.Seq}).Encode(sc); err != nil {
				return
			}
		}
	}()

	c, err := Dial(sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := [32]byte{byte(i)}
			errs <- c.Put(context.Background(), key, []byte{byte(i), byte(i + 1)})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent put failed: %v", err)
		}
	}
}

// TestOversizedFrameRejected: a frame whose data exceeds MaxData is rejected
// client-side before any byte is written.
func TestOversizedFrameRejected(t *testing.T) {
	sock := shortSockPath(t, "srv2")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }()
	c, err := Dial(sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Put(context.Background(), [32]byte{1}, make([]byte, proto.MaxData+1)); err == nil {
		t.Fatal("expected oversized Put to be rejected")
	}
}
