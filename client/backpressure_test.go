package client

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/elcoosp/solera/internal/proto"
	"github.com/elcoosp/solera/internal/soleraerr"
)

// TestPutBackpressureIsTyped: an OpBackpressure reply surfaces as the typed
// soleraerr.ErrBackpressure so callers can retry without parsing strings.
func TestPutBackpressureIsTyped(t *testing.T) {
	sock := shortSockPath(t, "bp")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		sc, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = sc.Close() }()
		f, err := proto.Decode(sc)
		if err != nil {
			return
		}
		_ = (&proto.Frame{Op: proto.OpBackpressure, Seq: f.Seq}).Encode(sc)
	}()

	c, err := Dial(sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	err = c.Put(context.Background(), [32]byte{1}, []byte("x"))
	if !errors.Is(err, soleraerr.ErrBackpressure) {
		t.Fatalf("expected ErrBackpressure, got %v", err)
	}
}
