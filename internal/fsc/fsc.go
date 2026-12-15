// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// The session model constants of the command line guide: six wrong
// password entries suspend the login and ten idle minutes drop the
// privileged session. Both run on the virtual clock.
const (
	lockoutFailures = 6
	lockoutDuration = 30 * time.Minute
	idleDropAfter   = 10 * time.Minute
	// maxLineLength caps one received line including its newline: a
	// longer line drops the connection, the same guard the gauge
	// port applies to its request buffer.
	maxLineLength = 1024
	// defaultPassword is the factory default of both password gates,
	// kept overridable in Options and documented as fidelity rather
	// than a security boundary.
	defaultPassword = "hello"
)

// ReadIdleTimeout is the wall-clock idle deadline of the command
// line port: a connection that completes no read for this long is
// closed and the single session slot frees. Simulator policy, not
// device fidelity: the virtual idle drop and the lockout stay on the
// virtual clock. Package-level so tests can shorten it.
var ReadIdleTimeout = 15 * time.Minute

// Options configures one FSC3000 controller simulator.
type Options struct {
	// Path is the connection path the prompts follow: ethernet,
	// modem or direct (default ethernet).
	Path string
	// RemotePassword gates the ethernet and modem entry (default
	// hello, compared case sensitively).
	RemotePassword string
	// MainPassword gates the privileged HELLO command (default
	// hello, compared case sensitively).
	MainPassword string
	// Echo echoes every typed line back before the answer.
	Echo bool
	// Authorise is the route the SET PUMP ON command takes into the
	// fuelling point: the same body the control plane action runs.
	Authorise func(fuellingPoint string, preset contract.Preset, userID string) error
}

// tankRow is one row of the controller tank table: the FSC owned
// tank view the SET TANK command writes and SHOW TANK reads back.
// It starts from the core stock and stays in memory per boot.
type tankRow struct {
	fuelType int               // the fuel type code, the product position
	quantity contract.VolumeML // the tank level the controller sees
	low      contract.VolumeML // the low level alarm point
}

// Controller is the FSC3000 command line simulator. It reads the
// station core and the virtual clock, buffers the transactions it
// observes on the controller service and serves the command line one
// connection at a time, like the one terminal a real controller
// serves per port.
type Controller struct {
	mu   sync.Mutex
	core *core.Station
	clk  *clock.Clock
	o    Options
	doc  contract.StationDocument

	// connMu guards curConn and closed: the session connection being
	// served (the port serves one at a time) and whether the shutdown
	// already ran. CloseConn closes the session and arms the flag; a
	// session starting after that returns at once, so no accepted
	// connection outlives the shutdown.
	connMu  sync.Mutex
	closed  bool
	curConn net.Conn

	txns  map[int64]contract.Transaction
	order []int64

	// The FSC owned configuration, in memory per boot only: the
	// tank table and the network values the SET commands write and
	// the SHOW commands read back, plus the per position max fuel
	// the CONFIGURE command writes and the SET PUMP ON preset
	// carries.
	tanks       map[int]tankRow
	hostIP      string
	hostPort    int
	hostTimeout int
	hostMQF     int
	dhcp        bool
	ipAddr      string
	ipPort      int
	posMaxFuel  map[int]int

	// The device wide login lockout: six consecutive bad password
	// entries suspend every login on the port, a reconnect included,
	// until the virtual clock passes the suspension end.
	failures    int
	lockedUntil time.Time

	// observer receives the command line's anomaly events
	// (unknown_command, line_too_long); conns counts the served
	// connection (zero or one: the port serves one session at a
	// time).
	observer func(event string)
	conns    int

	// activity is the wall-clock unix second of the last completed
	// read (0 when none), the gauge the station exposes as
	// forecourt_sim_last_activity_seconds.
	activity int64
}

// New builds a controller on top of the station core and the virtual
// clock. An empty path falls back to ethernet, the empty passwords to
// the factory defaults.
func New(c *core.Station, clk *clock.Clock, o Options) *Controller {
	if o.Path == "" {
		o.Path = "ethernet"
	}
	o.Path = strings.ToLower(o.Path)
	switch o.Path {
	case "ethernet", "modem", "direct":
	default:
		o.Path = "ethernet"
	}
	if o.RemotePassword == "" {
		o.RemotePassword = defaultPassword
	}
	if o.MainPassword == "" {
		o.MainPassword = defaultPassword
	}
	doc := c.Doc()
	tanks := map[int]tankRow{}
	posMaxFuel := map[int]int{}
	pos := map[string]int{}
	for i, p := range doc.Products {
		pos[p.ID] = i + 1
	}
	for i, t := range doc.Tanks {
		tanks[i+1] = tankRow{
			fuelType: pos[t.ProductID],
			quantity: c.Stock(t.ID),
		}
	}
	for i := range doc.FuellingPoints {
		posMaxFuel[i+1] = defaultMaxFuelL
	}
	return &Controller{
		core:        c,
		clk:         clk,
		o:           o,
		doc:         doc,
		txns:        map[int64]contract.Transaction{},
		order:       []int64{},
		tanks:       tanks,
		hostTimeout: 15,
		hostMQF:     500,
		dhcp:        true,
		ipPort:      10001,
		posMaxFuel:  posMaxFuel,
	}
}

// mainPassword and remotePassword read the current gate passwords:
// the SET PASSWORD command rewrites them under the controller lock,
// so the gates read them through the lock too.
func (c *Controller) mainPassword() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.o.MainPassword
}

func (c *Controller) remotePassword() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.o.RemotePassword
}

// expireLockout clears the login suspension once the virtual clock
// has passed its end; the failure count starts over afterwards.
func (c *Controller) expireLockout(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lockedUntil.IsZero() && !now.Before(c.lockedUntil) {
		c.lockedUntil = time.Time{}
		c.failures = 0
	}
}

// lockedOut reports whether logins on the port are suspended.
func (c *Controller) lockedOut() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.lockedUntil.IsZero()
}

// clearFailures resets the consecutive failure count after a correct
// password entry.
func (c *Controller) clearFailures() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = 0
}

// countFailure records one bad password entry and, at the sixth
// consecutive one, suspends logins on the port for the lockout
// duration.
func (c *Controller) countFailure() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	if c.failures >= lockoutFailures {
		c.lockedUntil = c.clk.Now().Add(lockoutDuration)
	}
	return c.failures
}

// Observe receives one controller envelope: the event.transaction
// envelopes land in the transaction buffer, everything else is
// ignored. A transaction id is buffered once (the same event can
// arrive from the capture hook and the frame hook).
func (c *Controller) Observe(env contract.Envelope) {
	if env.Type != "event.transaction" {
		return
	}
	var txn contract.Transaction
	if json.Unmarshal(env.Data, &txn) != nil {
		return
	}
	if txn.TransactionID <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, dup := c.txns[txn.TransactionID]; dup {
		return
	}
	c.txns[txn.TransactionID] = txn
	c.order = append(c.order, txn.TransactionID)
}

// Reset clears the transaction buffer. A station restore rewinds
// the core's transaction sequence, so the buffer must not keep the
// transactions of the abandoned timeline: their numbers are reused
// on the new timeline and the dedupe would swallow them.
func (c *Controller) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.txns = map[int64]contract.Transaction{}
	c.order = c.order[:0]
}

// command dispatches one command line at a logged in prompt. SHOW
// routes to the readouts, SET and CONFIGURE to the FSC owned
// configuration writes; every other command is unknown.
func (c *Controller) command(s *Session, line string) []byte {
	trimmed := strings.TrimSpace(line)
	up := strings.ToUpper(trimmed)
	switch {
	case up == "SHOW" || strings.HasPrefix(up, "SHOW "):
		return c.show(s, trimmed[4:])
	case up == "SH" || strings.HasPrefix(up, "SH "):
		return c.show(s, trimmed[2:])
	case up == "SET" || strings.HasPrefix(up, "SET "):
		return c.set(s, strings.TrimSpace(trimmed[3:]))
	case up == "CONFIGURE" || strings.HasPrefix(up, "CONFIGURE "):
		return c.configure(s, strings.TrimSpace(trimmed[len("CONFIGURE"):]))
	}
	c.notify("unknown_command")
	return []byte("UNKNOWN COMMAND\r\n" + s.prompt())
}

// SetObserver installs the anomaly observer: it receives
// unknown_command and line_too_long. A nil observer (the default)
// removes it.
func (c *Controller) SetObserver(fn func(event string)) {
	c.mu.Lock()
	c.observer = fn
	c.mu.Unlock()
}

// Connections is how many connections the port serves right now:
// zero or one, the port serves one session at a time.
func (c *Controller) Connections() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conns
}

// LastActivityUnix is the wall-clock second of the last completed
// read on this port (0 when no read has completed).
func (c *Controller) LastActivityUnix() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activity
}

// markActivity stamps the wall clock after one completed read.
func (c *Controller) markActivity() {
	c.mu.Lock()
	c.activity = time.Now().Unix()
	c.mu.Unlock()
}

// notify hands one anomaly event to the observer.
func (c *Controller) notify(event string) {
	c.mu.Lock()
	fn := c.observer
	c.mu.Unlock()
	if fn != nil {
		fn(event)
	}
}

// ServeOn accepts connections on l and serves them one at a time: the
// next connection is handled after the current one closes. It returns
// when the listener closes.
func (c *Controller) ServeOn(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		c.serveConn(conn)
	}
}

// CloseConn closes the session connection being served and arms the
// closed flag: a session starting afterwards returns at once. The
// shutdown path calls it so a station whose Serve returned has
// closed every connection it accepted.
func (c *Controller) CloseConn() {
	c.connMu.Lock()
	c.closed = true
	conn := c.curConn
	c.connMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// serveConn handles one connection to EOF: every line the terminal
// sends is fed to the session and the session's answer is written
// back. The session closes the connection on BYE.
func (c *Controller) serveConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	c.connMu.Lock()
	if c.closed {
		c.connMu.Unlock()
		return
	}
	c.curConn = conn
	c.connMu.Unlock()
	defer func() {
		c.connMu.Lock()
		c.curConn = nil
		c.connMu.Unlock()
	}()
	c.mu.Lock()
	c.conns++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.conns--
		c.mu.Unlock()
	}()
	s := c.newSession()
	if greeting := s.greeting(); len(greeting) > 0 {
		if _, err := conn.Write(greeting); err != nil {
			return
		}
	}
	r := bufio.NewReaderSize(conn, maxLineLength+1)
	for {
		var line []byte
		for {
			if err := conn.SetReadDeadline(time.Now().Add(ReadIdleTimeout)); err != nil {
				return
			}
			chunk, err := r.ReadSlice('\n')
			if len(line)+len(chunk) > maxLineLength {
				// the running length passed the cap: drop the
				// connection now, newline or not (the
				// accumulation itself stays bounded, like the
				// gauge port drops an over-long frame)
				c.notify("line_too_long")
				return
			}
			line = append(line, chunk...)
			if err == nil {
				c.markActivity()
				c.notify("msg_in")
				break
			}
			if err == bufio.ErrBufferFull {
				c.markActivity()
				continue
			}
			if errors.Is(err, os.ErrDeadlineExceeded) {
				// the wall-clock idle deadline fired: the
				// silent session drops and the slot frees
				c.notify("idle_timeout")
			}
			return
		}
		out := s.Feed(strings.TrimRight(string(line), "\r\n"))
		if len(out) > 0 {
			if _, err := conn.Write(out); err != nil {
				return
			}
			c.notify("msg_out")
		}
		if s.closed {
			return
		}
	}
}
