// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"io"
	"net"
	"testing"
	"time"
)

// TestServeConnAfterCloseReturnsAtOnce: CloseConn arms the closed
// flag; a session accepted in the window between the close and its
// own serve must return at once (closing its socket, counting no
// connection) instead of serving forever with no owner left to close
// it after the station stopped.
func TestServeConnAfterCloseReturnsAtOnce(t *testing.T) {
	g := newGauge(t)
	g.CloseConn()
	local, remote := net.Pipe()
	remote.SetReadDeadline(time.Now().Add(3 * time.Second))
	done := make(chan struct{})
	go func() {
		g.serveConn(local)
		close(done)
	}()
	if _, err := remote.Read(make([]byte, 8)); err != io.EOF {
		t.Fatalf("the late session's socket must be closed, got: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("serveConn must return at once for a late session")
	}
	if got := g.Connections(); got != 0 {
		t.Fatalf("a late session must not count as a connection, got %d", got)
	}
}
