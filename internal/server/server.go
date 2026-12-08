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
	"strconv"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// maxFrame is the frame size cap (1 MiB).
const maxFrame = 1 << 20

// Now stamps the last-resort internal_error frames; the app can leave
// the default because a deterministic run never produces one.
var Now = func() string { return time.Now().UTC().Format(contract.TsLayout) }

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

// Handler processes one envelope with the connection's request-id
// memory; a nil response with a nil error sends nothing.
type Handler func(env contract.Envelope, mem *ConnMemory) (*contract.Envelope, error)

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

func itoa(i int) string { return strconv.Itoa(i) }

// Serve opens a listener and serves one goroutine per connection with
// a per-connection write mutex. Handler errors answer a response with
// ok:false and code internal_error. The caller stops the listener by
// closing it.
func Serve(addr string, handler Handler, onConn, onDrop func()) (net.Listener, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			if onConn != nil {
				onConn()
			}
			go func(c net.Conn) {
				defer func() {
					c.Close()
					if onDrop != nil {
						onDrop()
					}
				}()
				serveConn(c, handler)
			}(conn)
		}
	}()
	return l, nil
}

func serveConn(conn net.Conn, handler Handler) {
	mem := NewConnMemory()
	var writeMu sync.Mutex
	r := bufio.NewReader(conn)
	for {
		env, err := ReadFrame(r)
		if err != nil {
			return
		}
		resp, herr := handler(env, mem)
		if herr != nil {
			data, _ := json.Marshal(contract.ResponseData{
				OK:    false,
				Error: &contract.Error{Code: "internal_error", Message: herr.Error()},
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
		writeMu.Lock()
		err = WriteFrame(conn, *resp)
		writeMu.Unlock()
		if err != nil {
			return
		}
	}
}
