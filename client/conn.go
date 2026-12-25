// Package client provides the Solera client connection over a Unix domain
// socket using the binary wire protocol.
//
// A Conn owns exactly one reader goroutine for its lifetime: it demultiplexes
// responses by sequence number to the waiting caller. Requests are serialized
// on the write side, bounded by maxPending, and every call carries a deadline
// derived from its context (defaultCallTimeout when the context has none). A
// timed-out call does not leak a goroutine: its pending entry is removed and
// the shared reader keeps running until the connection is closed.
package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/elcoosp/solera/internal/proto"
	"github.com/elcoosp/solera/internal/soleraerr"
)

const (
	maxPending         = 128
	defaultCallTimeout = 5 * time.Second
)

var (
	errClosed     = errors.New("solera: client closed")
	errUnexpected = errors.New("solera: unexpected response")
	errServer     = errors.New("solera: server error")
	errTimeout    = errors.New("solera: operation timed out")
	errTooMany    = errors.New("solera: too many in-flight requests")
)

// Handle references a block in the shared arena.
type Handle = proto.Handle

type result struct {
	frame proto.Frame
	err   error
}

// Conn is a client connection to solerad over UDS.
type Conn struct {
	conn net.Conn

	wmu sync.Mutex // serializes frame writes

	mu      sync.Mutex
	seq     uint32
	closed  bool
	pending map[uint32]chan result

	closeOnce sync.Once
}

// Dial connects to solerad at addr (a UDS path) and starts the reader
// goroutine owned by the connection.
func Dial(addr string) (*Conn, error) {
	c, err := net.Dial("unix", addr)
	if err != nil {
		return nil, fmt.Errorf("solera: dial %s: %w", addr, err)
	}
	conn := &Conn{conn: c, pending: make(map[uint32]chan result)}
	go conn.readLoop()
	return conn, nil
}

// readLoop decodes responses and routes them to the caller waiting on the
// matching sequence number. It exits when the connection is closed or errors.
func (c *Conn) readLoop() {
	for {
		f, err := proto.Decode(c.conn)
		if err != nil {
			c.failPending(err)
			return
		}
		c.mu.Lock()
		ch, ok := c.pending[f.Seq]
		if ok {
			delete(c.pending, f.Seq)
		}
		c.mu.Unlock()
		if ok {
			ch <- result{frame: f}
		}
	}
}

func (c *Conn) failPending(err error) {
	c.mu.Lock()
	c.closed = true
	for seq, ch := range c.pending {
		ch <- result{err: err}
		delete(c.pending, seq)
	}
	c.mu.Unlock()
}

func (c *Conn) nextSeq() (uint32, chan result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, nil, errClosed
	}
	if len(c.pending) >= maxPending {
		return 0, nil, errTooMany
	}
	c.seq++
	seq := c.seq
	ch := make(chan result, 1)
	c.pending[seq] = ch
	return seq, ch, nil
}

func (c *Conn) dropPending(seq uint32) {
	c.mu.Lock()
	delete(c.pending, seq)
	c.mu.Unlock()
}

// roundTrip sends f and waits for the response with the matching sequence.
func (c *Conn) roundTrip(ctx context.Context, f proto.Frame) (proto.Frame, error) {
	if err := ctx.Err(); err != nil {
		return proto.Frame{}, fmt.Errorf("solera: context error: %w", err)
	}
	seq, ch, err := c.nextSeq()
	if err != nil {
		return proto.Frame{}, err
	}
	f.Seq = seq

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(defaultCallTimeout)
	}
	c.wmu.Lock()
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		c.wmu.Unlock()
		c.dropPending(seq)
		return proto.Frame{}, fmt.Errorf("solera: set write deadline: %w", err)
	}
	encErr := f.Encode(c.conn)
	c.wmu.Unlock()
	if encErr != nil {
		c.dropPending(seq)
		return proto.Frame{}, fmt.Errorf("solera: encode frame: %w", encErr)
	}

	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			return proto.Frame{}, r.err
		}
		return r.frame, nil
	case <-ctx.Done():
		c.dropPending(seq)
		return proto.Frame{}, errTimeout
	case <-timer.C:
		c.dropPending(seq)
		return proto.Frame{}, errTimeout
	}
}

// Put stores data under key.
func (c *Conn) Put(ctx context.Context, key [32]byte, data []byte) error {
	if len(data) > proto.MaxData {
		return errors.New("solera: data too large")
	}
	r, err := c.roundTrip(ctx, proto.Frame{Op: proto.OpPut, Key: key, Data: data})
	if err != nil {
		return fmt.Errorf("solera: put: %w", err)
	}
	switch r.Op {
	case proto.OpOK:
		return nil
	case proto.OpBackpressure:
		return fmt.Errorf("solera: put: %w", soleraerr.ErrBackpressure)
	case proto.OpErr:
		return errServer
	default:
		return errUnexpected
	}
}

// Get pins the block for key and returns a handle plus the block bytes read
// from the shared arena.
func (c *Conn) Get(ctx context.Context, key [32]byte) (Handle, []byte, error) {
	r, err := c.roundTrip(ctx, proto.Frame{Op: proto.OpGet, Key: key})
	if err != nil {
		return Handle{}, nil, fmt.Errorf("solera: get: %w", err)
	}
	switch r.Op {
	case proto.OpErr:
		return Handle{}, nil, errServer
	case proto.OpNotFound:
		return Handle{}, nil, proto.ErrNotFound
	case proto.OpData:
		if len(r.Data) < 16 {
			return Handle{}, nil, errors.New("solera: bad frame")
		}
		h, err := proto.DecodeHandle(r.Data[:16])
		if err != nil {
			return Handle{}, nil, fmt.Errorf("solera: decode handle: %w", err)
		}
		return h, r.Data[16:], nil
	default:
		return Handle{}, nil, errUnexpected
	}
}

// Release unpins the block referenced by h.
func (c *Conn) Release(h Handle) error {
	r, err := c.roundTrip(context.Background(), proto.Frame{Op: proto.OpRel, Data: proto.EncodeHandle(h)})
	if err != nil {
		return fmt.Errorf("solera: release: %w", err)
	}
	if r.Op != proto.OpOK {
		return errServer
	}
	return nil
}

// Delete removes key from the cache.
func (c *Conn) Delete(ctx context.Context, key [32]byte) error {
	r, err := c.roundTrip(ctx, proto.Frame{Op: proto.OpDel, Key: key})
	if err != nil {
		return fmt.Errorf("solera: delete: %w", err)
	}
	switch r.Op {
	case proto.OpOK:
		return nil
	case proto.OpBackpressure:
		return fmt.Errorf("solera: delete: %w", soleraerr.ErrBackpressure)
	case proto.OpErr:
		return errServer
	default:
		return errUnexpected
	}
}

// Close closes the connection and unblocks the reader. Any in-flight calls
// receive an error.
func (c *Conn) Close() error {
	var cerr error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		cerr = c.conn.Close()
	})
	if cerr != nil {
		return fmt.Errorf("solera: close conn: %w", cerr)
	}
	return nil
}
