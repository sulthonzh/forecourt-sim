// SPDX-License-Identifier: Apache-2.0
// Package server holds the NDJSON frame codec and the TCP listener
// shared by every JSON device interface (controller, dispenser,
// payment). One JSON object per line, frames up to 1 MiB.
package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// maxFrame is the frame size cap (1 MiB).
const maxFrame = 1 << 20

// WriteTimeout bounds every device-facing write: a client that
// stops reading is dropped (the write fails, the connection
// closes and the listener's cleanup runs) instead of stalling the
// broadcaster. Package-level so tests can shorten it.
var WriteTimeout = 5 * time.Second

// Now stamps the last-resort internal_error frames; the app can leave
// the default because a deterministic run never produces one. A
// manual-clock station overrides it with the station clock at boot;
// a wall-clock boot restores the default (the override is package
// state, and a test binary loads stations of both modes in one
// process).
var Now = func() string { return time.Now().UTC().Format(contract.TsLayout) }

// OnHandlerError receives the raw error of the latent handler-error
// path; the wire message stays generic. The app wires the operation
// log here at boot (a nil function stays silent, and a nil logger
// inside the app stays silent too - the oplog package's contract).
// The device and codec packages import no telemetry package; the app
// owns the wiring.
var OnHandlerError func(c Conn, env contract.Envelope, err error)

// handlerErrorMessage is the generic wire message of the latent
// handler-error path: raw Go error text never reaches the wire.
const handlerErrorMessage = "internal error"

// ErrFrameTooLarge is returned for lines beyond maxFrame.
var ErrFrameTooLarge = errors.New("frame too large")

// ReadFrame reads one newline delimited envelope.
func ReadFrame(r *bufio.Reader) (contract.Envelope, error) {
	var env contract.Envelope
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if err == bufio.ErrBufferFull {
			if len(buf) > maxFrame {
				return env, ErrFrameTooLarge
			}
			continue
		}
		if err != nil {
			if err == io.EOF && len(buf) > 0 {
				break
			}
			return env, err
		}
		break
	}
	if len(buf) > maxFrame {
		return env, ErrFrameTooLarge
	}
	line := buf
	line = trimNewline(line)
	if len(line) == 0 {
		return env, errors.New("empty frame")
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return env, err
	}
	return env, nil
}

func trimNewline(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

// WriteFrame marshals the envelope and writes it with a newline.
func WriteFrame(w io.Writer, env contract.Envelope) error {
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

// Conn is a served connection: handlers may write frames themselves
// (the fcc does, so responses honour the mute queue).
type Conn interface {
	WriteFrame(env contract.Envelope) error
	ID() int64
	// Close ends the connection; the shutdown path uses it so a
	// station whose Serve returned leaves no client connection open.
	Close() error
}

type tcpConn struct {
	c          net.Conn
	mu         sync.Mutex
	id         int64
	onWriteErr func(Conn, error)
}

func (t *tcpConn) WriteFrame(env contract.Envelope) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = t.c.SetWriteDeadline(time.Now().Add(WriteTimeout))
	err := WriteFrame(t.c, env)
	if err != nil {
		// drop the client: closing unblocks the read loop, whose
		// cleanup removes the connection from the listener's set
		_ = t.c.Close()
		if t.onWriteErr != nil {
			t.onWriteErr(t, err)
		}
	}
	return err
}

func (t *tcpConn) ID() int64 { return t.id }

func (t *tcpConn) Close() error { return t.c.Close() }

// Handler processes one envelope with the connection handle and the
// connection's request-id memory. A nil response with a nil error
// sends nothing (the handler already wrote its frames); a handler
// error answers a response with ok:false and code internal_error.
type Handler func(c Conn, env contract.Envelope, mem *ConnMemory) (*contract.Envelope, error)

// ConnMemory is the per-connection request-id memory: the stored
// original responses of a connection, FIFO eviction past 4096 entries.
type ConnMemory struct {
	max       int
	responses map[string]contract.Envelope
	order     []string
}

// NewConnMemory returns an empty memory (capacity 4096).
func NewConnMemory() *ConnMemory {
	return &ConnMemory{
		max:       4096,
		responses: map[string]contract.Envelope{},
	}
}

// Store remembers the response envelope of a request id.
func (m *ConnMemory) Store(id string, env contract.Envelope) {
	if id == "" {
		return
	}
	if _, dup := m.responses[id]; !dup {
		m.order = append(m.order, id)
	}
	m.responses[id] = env
	for len(m.order) > m.max {
		oldest := m.order[0]
		m.order = m.order[1:]
		delete(m.responses, oldest)
	}
}

// Lookup returns the stored response of a request id.
func (m *ConnMemory) Lookup(id string) (contract.Envelope, bool) {
	env, ok := m.responses[id]
	return env, ok
}

// Serve opens a listener and serves one goroutine per connection.
// onConn receives the connection (the fcc registers it as a
// subscriber); onDrop fires when it closes. The caller stops the
// listener by closing it.
func Serve(addr string, handler Handler, onConn func(Conn), onDrop func(Conn)) (net.Listener, error) {
	return ServeObserved(addr, handler, onConn, onDrop, Observer{})
}

// MaxConns is the per-listener cap on concurrent connections: past
// it the listener accepts, closes at once, sends no bytes and
// reports the shed.
const MaxConns = 64

// Observer reports the connection lifecycle: OnEnd fires with the
// error that ended the read loop (io.EOF on a client close,
// ErrFrameTooLarge on an over-length frame), OnShed when a
// connection is dropped at the cap. Both may be nil.
type Observer struct {
	OnEnd  func(c Conn, err error)
	OnShed func(c Conn)
	// OnWriteErr fires when a write to the connection failed and
	// the connection was closed for it (a stalled reader past the
	// write deadline). May be nil.
	OnWriteErr func(c Conn, err error)
}

// ServeObserved is Serve with the connection cap and an observer; a
// zero observer keeps Serve's behaviour.
func ServeObserved(addr string, handler Handler, onConn func(Conn), onDrop func(Conn), o Observer) (net.Listener, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	var nextID int64
	var idMu sync.Mutex
	var activeMu sync.Mutex
	active := 0
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			idMu.Lock()
			nextID++
			id := nextID
			idMu.Unlock()
			c := &tcpConn{c: conn, id: id, onWriteErr: o.OnWriteErr}
			activeMu.Lock()
			if active >= MaxConns {
				activeMu.Unlock()
				conn.Close()
				if o.OnShed != nil {
					o.OnShed(c)
				}
				continue
			}
			active++
			activeMu.Unlock()
			if onConn != nil {
				onConn(c)
			}
			go func(cc *tcpConn) {
				defer func() {
					cc.c.Close()
					if onDrop != nil {
						onDrop(cc)
					}
					activeMu.Lock()
					active--
					activeMu.Unlock()
				}()
				err := serveConn(cc, handler)
				if o.OnEnd != nil {
					o.OnEnd(cc, err)
				}
			}(c)
		}
	}()
	return l, nil
}

// serveConn reads frames and answers them until the read loop ends;
// it returns the error that ended it.
func serveConn(c *tcpConn, handler Handler) error {
	mem := NewConnMemory()
	r := bufio.NewReader(c.c)
	for {
		env, err := ReadFrame(r)
		if err != nil {
			return err
		}
		resp, herr := handler(c, env, mem)
		if herr != nil {
			// latent path: no handler returns an error today, so
			// this branch is verified by inspection and carries no
			// dedicated RED (wave-5 ruling). The wire message is the
			// generic constant; the raw error goes to the operation
			// log through OnHandlerError, and the frame ts comes from
			// Now so a manual-clock station stamps no wall time.
			if OnHandlerError != nil {
				OnHandlerError(c, env, herr)
			}
			data, _ := json.Marshal(contract.ResponseData{
				OK:    false,
				Error: &contract.Error{Code: contract.CodeInternalError, Message: handlerErrorMessage},
			})
			resp = &contract.Envelope{
				V:    1,
				Type: "response",
				ID:   env.ID,
				Ts:   Now(),
				Data: data,
			}
		}
		if resp == nil {
			continue
		}
		if err := c.WriteFrame(*resp); err != nil {
			return err
		}
	}
}
