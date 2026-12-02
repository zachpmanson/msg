package main

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	"mellium.im/xmpp"
)

const xmppWriteTimeout = 15 * time.Second

// xmppTransport sits below STARTTLS and WebSocket TLS so it also covers
// writes they generate themselves (e.g. WebSocket pongs).
type xmppTransport struct {
	net.Conn
	mu               sync.Mutex
	writeTimeout     time.Duration
	negotiationLimit time.Time
}

// Mellium sets and clears these deadlines from asynchronous context watchers.
// In particular, TLS forwards SetWriteDeadline to us even after STARTTLS.
// Only Write sets the socket's write deadline; read deadlines still pass through.
func (*xmppTransport) SetDeadline(time.Time) error      { return nil }
func (*xmppTransport) SetWriteDeadline(time.Time) error { return nil }

func (c *xmppTransport) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	deadline := time.Now().Add(c.writeTimeout)
	if !c.negotiationLimit.IsZero() && c.negotiationLimit.Before(deadline) {
		deadline = c.negotiationLimit
	}
	if err := c.Conn.SetWriteDeadline(deadline); err != nil {
		c.Conn.Close()
		return 0, err
	}
	n, err := c.Conn.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		// A failed write can leave TLS or XML unusable. Close the socket,
		// not just the XML output stream, to wake Session.Serve's reader.
		c.Conn.Close()
	}
	return n, err
}

func negotiateTransport(ctx context.Context, raw net.Conn, negotiate func(context.Context, net.Conn) (*xmpp.Session, error)) (*xmpp.Session, error) {
	deadline, _ := ctx.Deadline()
	c := &xmppTransport{Conn: raw, writeTimeout: xmppWriteTimeout, negotiationLimit: deadline}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	if err := raw.SetReadDeadline(deadline); err != nil {
		raw.Close()
		return nil, err
	}
	session, err := negotiate(ctx, c)
	if err != nil {
		raw.Close()
		return nil, err
	}
	// Stop the cancellation hook before handing a live session back. No
	// session I/O runs concurrently with this negotiation-to-ready transition.
	if !stop() || ctx.Err() != nil {
		raw.Close()
		return nil, ctx.Err()
	}
	c.negotiationLimit = time.Time{}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		raw.Close()
		return nil, err
	}
	return session, nil
}
