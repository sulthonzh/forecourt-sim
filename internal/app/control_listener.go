// SPDX-License-Identifier: Apache-2.0
// The control plane connection cap (SEC-5) and the deadline-drop
// counter (OBS-2): the acceptDevice pattern applied to the HTTP
// listener, plus a conn wrapper that counts a read the deadline
// closed.
package app

import (
	"errors"
	"net"
	"os"
	"sync"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// controlListener caps the control plane's live connections at
// server.MaxConns, the same bound the device listeners apply: a
// connection past the cap is accepted, closed at once, sent no bytes
// and counted. Every served connection is wrapped so a read that
// died on the deadline counts at Close.
type controlListener struct {
	net.Listener
	st  *Station
	seq int64
}

func (cl *controlListener) Accept() (net.Conn, error) {
	// shed connections loop here instead of returning a temporary
	// accept error: an error return would put http.Server.Serve's
	// plain-text line on stderr (the JSON oplog is the only stderr
	// voice) and engage its exponential accept backoff under a flood.
	for {
		c, err := cl.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if cl.st.controlConns.count() >= server.MaxConns {
			_ = c.Close()
			cl.st.m.shedConn("control")
			cl.st.log.Log("warn", "connection_shed", map[string]any{"listener": "control"})
			continue
		}
		// Accept runs on the single Serve goroutine: seq needs no lock.
		cl.seq++
		cc := &controlConn{Conn: c, st: cl.st, id: cl.seq}
		cl.st.controlConns.add(cc)
		return cc, nil
	}
}

// controlConn wraps one control plane connection: a read that ends
// on the deadline arms a flag and Close counts the drop, so the
// slowloris defense firing is visible in /metrics.
type controlConn struct {
	net.Conn
	st *Station
	id int64

	mu          sync.Mutex
	readDropped bool
}

func (c *controlConn) ID() int64 { return c.id }

// WriteFrame exists so the connSet tracks one connection shape; it
// is never called: the control plane is HTTP, not the NDJSON wire.
func (c *controlConn) WriteFrame(_ contract.Envelope) error {
	return errors.New("writeframe on a control connection")
}

func (c *controlConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil && errors.Is(err, os.ErrDeadlineExceeded) {
		c.mu.Lock()
		c.readDropped = true
		c.mu.Unlock()
	}
	return n, err
}

func (c *controlConn) Close() error {
	c.mu.Lock()
	dropped := c.readDropped
	// clear under the lock: a second Close (http.Server's ConnState
	// path races the handler's defer) must not double-count the drop
	c.readDropped = false
	c.mu.Unlock()
	err := c.Conn.Close()
	if dropped {
		c.st.m.controlDeadlineDrop()
	}
	return err
}
