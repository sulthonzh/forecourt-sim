// SPDX-License-Identifier: Apache-2.0
package app

import (
	"net"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestControlConnCapDefault pins the shipped control connection cap:
// server.MaxConns, the same bound the device listeners apply. The
// mechanism test injects nothing; 64 raw connections are the bound.
func TestControlConnCapDefault(t *testing.T) {
	if server.MaxConns != 64 {
		t.Fatalf("control connection cap default: want server.MaxConns 64, got %d", server.MaxConns)
	}
}

// TestControlConnectionCapSheds: the 65th concurrent control
// connection is closed at once with no bytes and counted (SEC-5).
func TestControlConnectionCapSheds(t *testing.T) {
	st, stop := bootShed(t)
	defer stop()
	addr := st.Addresses()["control"]

	conns := make([]net.Conn, 0, server.MaxConns)
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(conns) < server.MaxConns {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		for st.controlConns.count() < len(conns) {
			if time.Now().After(deadline) {
				t.Fatal("the control connections did not register")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	sixtyFifth, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer sixtyFifth.Close()
	_ = sixtyFifth.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := sixtyFifth.Read(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("the 65th control connection must be shed at once: no close within 2s")
			}
			break
		}
	}
	deadline = time.Now().Add(2 * time.Second)
	for st.m.shedCount("control") < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("the 65th connection must count one shed, got %d", st.m.shedCount("control"))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestControlDeadlineDropCounted: a stalled-header connection the
// read deadline closes counts one
// forecourt_sim_control_read_deadline_drops_total (OBS-2).
func TestControlDeadlineDropCounted(t *testing.T) {
	old := controlReadTimeout
	controlReadTimeout = 200 * time.Millisecond
	t.Cleanup(func() { controlReadTimeout = old })

	st, stop := bootShed(t)
	defer stop()
	conn, err := net.Dial("tcp", st.Addresses()["control"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET /healthz HTTP/1.1\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 256)
	for {
		if _, err := conn.Read(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("the read deadline must close the stalled-header connection")
			}
			break
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for st.m.controlDeadlineDrops.With().Value() < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("the deadline-drop counter must move, got %d", st.m.controlDeadlineDrops.With().Value())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
