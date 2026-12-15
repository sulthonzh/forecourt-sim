// SPDX-License-Identifier: Apache-2.0
package app

import (
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// closeCountingConn is a server.Conn double that counts its closes.
type closeCountingConn struct {
	id     int64
	closed int
}

func (c *closeCountingConn) WriteFrame(env contract.Envelope) error { return nil }
func (c *closeCountingConn) ID() int64                              { return c.id }
func (c *closeCountingConn) Close() error                           { c.closed++; return nil }

// TestConnSetClosesLateRegistration: the shutdown sweep arms the
// closed flag, and a connection accepted in the window between the
// sweep and its own registration must close itself. Registering into
// a swept set would leave the connection served forever with no
// owner left to close it - exactly the leak the shutdown invariant
// (a station whose Serve returned has closed every connection it
// accepted) forbids.
func TestConnSetClosesLateRegistration(t *testing.T) {
	cs := connSet{m: map[int64]server.Conn{}}
	early := &closeCountingConn{id: 1}
	cs.add(early)
	if early.closed != 0 {
		t.Fatalf("a live set must not close its connections: %d closes", early.closed)
	}
	cs.closeAll()
	if early.closed != 1 {
		t.Fatalf("the sweep must close the registered connection exactly once: %d closes", early.closed)
	}
	late := &closeCountingConn{id: 2}
	cs.add(late)
	if late.closed != 1 {
		t.Fatalf("a connection registering after the sweep must close itself: %d closes", late.closed)
	}
	if got := cs.count(); got != 0 {
		t.Fatalf("a swept set must stay empty, got %d connections", got)
	}
}
