// Package client provides the Solera client connection over a Unix domain
// socket using the binary wire protocol.
package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/elcoosp/solera/internal/proto"
)

var (
	errClosed     = errors.New("solera: client closed")
	errUnexpected = errors.New("solera: unexpected response")
	errServer     = errors.New("solera: server error")
	errTimeout    = errors.New("solera: operation timed out")
)

// Handle references a block in the shared arena.
type Handle = proto.Handle

// Conn is a client connection to solerad over UDS.
type Conn struct {
	conn   net.Conn
	mu     sync.Mutex
	seq    uint32
	closed bool
}

// Dial connects to solerad at addr (a UDS path).
func Dial(addr string) (*Conn, error) {
	c, err := net.Dial("unix", addr)
	if err != nil {
		return nil, fmt.Errorf("solera: dial %s: %w", addr, err)
	}
	return &Conn{conn: c}, nil
}

func (c *Conn) nextSeq() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	return c.seq
}

func (c *Conn) closedCheck() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errClosed
	}
	return nil
}

// Put stores data under key.
func (c *Conn) Put(ctx context.Context, key [32]byte, data []byte) error {
	if err := c.closedCheck(); err != nil {
		return err
	}
	if uint32(len(data)) > proto.MaxData {
		return errors.New("solera: data too large")
	}
	seq := c.nextSeq()
	f := proto.Frame{Op: proto.OpPut, Seq: seq, Key: key, Data: data}
	if err := f.Encode(c.conn); err != nil {
		c.markClosed()
		return fmt.Errorf("solera: encode put frame: %w", err)
	}
	r, err := c.readResponse(ctx, seq)
	if err != nil {
		return fmt.Errorf("solera: read put response: %w", err)
	}
	if r.Op == proto.OpErr {
		return errServer
	}
	return nil
}

// Get pins the block for key and returns a handle plus the block bytes read
// from the shared arena.
func (c *Conn) Get(ctx context.Context, key [32]byte) (Handle, []byte, error) {
	if err := c.closedCheck(); err != nil {
		return Handle{}, nil, err
	}
	seq := c.nextSeq()
	f := proto.Frame{Op: proto.OpGet, Seq: seq, Key: key}
	if err := f.Encode(c.conn); err != nil {
		c.markClosed()
		return Handle{}, nil, fmt.Errorf("solera: encode get frame: %w", err)
	}
	r, err := c.readResponse(ctx, seq)
	if err != nil {
		return Handle{}, nil, fmt.Errorf("solera: read get response: %w", err)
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
	case proto.OpPut, proto.OpGet, proto.OpDel, proto.OpRel, proto.OpOK:
		return Handle{}, nil, errUnexpected
	}
	return Handle{}, nil, errUnexpected
}

// Release unpins the block referenced by h.
func (c *Conn) Release(h Handle) error {
	if err := c.closedCheck(); err != nil {
		return err
	}
	seq := c.nextSeq()
	f := proto.Frame{Op: proto.OpRel, Seq: seq, Data: proto.EncodeHandle(h)}
	if err := f.Encode(c.conn); err != nil {
		c.markClosed()
		return fmt.Errorf("solera: encode release frame: %w", err)
	}
	r, err := c.readResponse(context.Background(), seq)
	if err != nil {
		return fmt.Errorf("solera: read release response: %w", err)
	}
	if r.Op == proto.OpErr {
		return errServer
	}
	return nil
}

// Delete removes key from the cache.
func (c *Conn) Delete(ctx context.Context, key [32]byte) error {
	if err := c.closedCheck(); err != nil {
		return err
	}
	seq := c.nextSeq()
	f := proto.Frame{Op: proto.OpDel, Seq: seq, Key: key}
	if err := f.Encode(c.conn); err != nil {
		c.markClosed()
		return fmt.Errorf("solera: encode delete frame: %w", err)
	}
	r, err := c.readResponse(ctx, seq)
	if err != nil {
		return fmt.Errorf("solera: read delete response: %w", err)
	}
	if r.Op == proto.OpErr {
		return errServer
	}
	return nil
}

// Close closes the connection. The server releases any pins held by this
// client on close (client crash frees its pins).
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	if err := c.conn.Close(); err != nil {
		return fmt.Errorf("solera: close conn: %w", err)
	}
	return nil
}

func (c *Conn) markClosed() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
}

func (c *Conn) readResponse(ctx context.Context, seq uint32) (proto.Frame, error) {
	type result struct {
		frame proto.Frame
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		for {
			f, err := proto.Decode(c.conn)
			if err != nil {
				ch <- result{err: err}
				return
			}
			if f.Seq == seq {
				ch <- result{frame: f}
				return
			}
			// Unexpected frame for another seq; ignore.
		}
	}()
	select {
	case <-ctx.Done():
		return proto.Frame{}, errTimeout
	case r := <-ch:
		return r.frame, r.err
	}
}
