// SPDX-License-Identifier: Apache-2.0
package fcc

import (
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// sweepConn is a server.Conn double that counts its closes.
type sweepConn struct {
	id     int64
	closed int
}

func (c *sweepConn) WriteFrame(env contract.Envelope) error { return nil }
func (c *sweepConn) ID() int64                              { return c.id }
func (c *sweepConn) Close() error                           { c.closed++; return nil }

// TestRegisterSinkAfterSweepClosesItself: CloseSubscribers arms the
// closed flag; a subscriber accepted in the window between the sweep
// and its own registration must close itself in registerSink. A plain
// registration would leave the subscriber served forever with no
// owner left to close it after the station stopped.
func TestRegisterSinkAfterSweepClosesItself(t *testing.T) {
	svc := newService(t)
	early := &sweepConn{id: 1}
	svc.registerSink(early)
	if early.closed != 0 {
		t.Fatalf("a live service must not close its subscribers: %d closes", early.closed)
	}
	svc.CloseSubscribers()
	if early.closed != 1 {
		t.Fatalf("the sweep must close the registered subscriber exactly once: %d closes", early.closed)
	}
	late := &sweepConn{id: 2}
	svc.registerSink(late)
	if late.closed != 1 {
		t.Fatalf("a subscriber registering after the sweep must close itself: %d closes", late.closed)
	}
	if got := svc.SubscriberCount(); got != 0 {
		t.Fatalf("a swept service must stay without subscribers, got %d", got)
	}
}
