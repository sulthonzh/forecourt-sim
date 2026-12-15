// SPDX-License-Identifier: Apache-2.0
package atg

import (
	"bufio"
	"errors"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/clock"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/core"
)

// profiles are the supported gauge profiles. They share the wire
// format; the Franklin profile differs only in its default TCP port
// (8001, the documented Veeder-Root compatible port) and the TLS-250
// profile differs only in the diagnostic code ranges, which stage B
// does not implement.
const (
	ProfileTLS2      = "tls2"
	ProfileTLS250    = "tls-250"
	ProfileFranklin  = "franklin"
	ProfileTLSHLD    = "tls-hld"
	defaultProfile   = ProfileTLS2
	maxRequestBuffer = 1024 // the console buffer is 128 characters; stay generous
)

// ReadIdleTimeout is the wall-clock idle deadline of the gauge port:
// a connection that completes no read for this long is closed and
// the single session slot frees. Simulator policy, not device
// fidelity. Package-level so tests can shorten it.
var ReadIdleTimeout = 15 * time.Minute

// Gauge is the tank gauge simulator. It reads the station core and
// the virtual clock and answers the serial format over TCP. The real
// console serves one host on one port, so ServeOn serves one
// connection at a time.
type Gauge struct {
	mu      sync.Mutex
	core    *core.Station
	clk     *clock.Clock
	profile string

	// connMu guards curConn and closed: the session connection being
	// served (the port serves one at a time) and whether the shutdown
	// already ran. CloseConn closes the session and arms the flag; a
	// session starting after that returns at once, so no accepted
	// connection outlives the shutdown.
	connMu  sync.Mutex
	closed  bool
	curConn net.Conn

	doc          contract.StationDocument
	productCodes map[string]byte

	active     map[string]gaugeAlarm // tank id -> active alarm
	history    []alarmRecord         // every occurrence and clear, in order
	lowLatched map[string]bool       // tank id -> the low condition has fired

	// serialSecurity is the six digit code and serialSecurityOn the
	// switch state of the HLD console's serial security. The switch
	// off default keeps every stage B byte identical.
	serialSecurity   string
	serialSecurityOn bool

	// obsMu guards observer and conns separately from mu: Handle
	// holds mu through dispatch and the observer fires from inside
	// it. The observer receives unknown_code and buffer_overflow;
	// conns counts the served connection (zero or one: the console
	// serves one host at a time).
	obsMu    sync.Mutex
	observer func(event string)
	conns    int

	// activity is the wall-clock unix second of the last completed
	// read (0 when none), the gauge the station exposes as
	// forecourt_sim_last_activity_seconds.
	activity int64
}

// New builds a gauge on top of the station core and the virtual
// clock. An unknown profile falls back to the default profile.
func New(c *core.Station, clk *clock.Clock, profile string) *Gauge {
	switch profile {
	case ProfileTLS2, ProfileTLS250, ProfileFranklin, ProfileTLSHLD:
	default:
		profile = defaultProfile
	}
	g := &Gauge{
		core:           c,
		clk:            clk,
		profile:        profile,
		productCodes:   map[string]byte{},
		active:         map[string]gaugeAlarm{},
		lowLatched:     map[string]bool{},
		serialSecurity: defaultSerialSecurity,
	}
	for i, p := range c.Doc().Products {
		if i < 26 {
			g.productCodes[p.ID] = byte('A' + i)
		} else {
			g.productCodes[p.ID] = '?'
		}
	}
	g.doc = c.Doc()
	return g
}

// Profile is the gauge's profile name.
func (g *Gauge) Profile() string { return g.profile }

// SetSecurity arms the HLD console's serial security switch with a
// six digit code; an empty code opens the switch again. The code
// itself can still be changed over the wire with S50400.
func (g *Gauge) SetSecurity(code string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if code == "" {
		g.serialSecurityOn = false
		return
	}
	g.serialSecurity = code
	g.serialSecurityOn = true
}

// SetObserver installs the anomaly observer: it receives
// unknown_code and buffer_overflow. A nil observer (the default)
// removes it.
func (g *Gauge) SetObserver(fn func(event string)) {
	g.obsMu.Lock()
	g.observer = fn
	g.obsMu.Unlock()
}

// Connections is how many connections the console serves right now:
// zero or one, the real console serves one host on one port.
func (g *Gauge) Connections() int {
	g.obsMu.Lock()
	defer g.obsMu.Unlock()
	return g.conns
}

// LastActivityUnix is the wall-clock second of the last completed
// read on this port (0 when no read has completed).
func (g *Gauge) LastActivityUnix() int64 {
	g.obsMu.Lock()
	defer g.obsMu.Unlock()
	return g.activity
}

// markActivity stamps the wall clock after one completed read.
func (g *Gauge) markActivity() {
	g.obsMu.Lock()
	g.activity = time.Now().Unix()
	g.obsMu.Unlock()
}

// notify hands one anomaly event to the observer.
func (g *Gauge) notify(event string) {
	g.obsMu.Lock()
	fn := g.observer
	g.obsMu.Unlock()
	if fn != nil {
		fn(event)
	}
}

// ServeOn accepts connections on l and serves them one at a time: the
// next connection is handled after the current one closes. It returns
// when the listener closes.
func (g *Gauge) ServeOn(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		g.serveConn(conn)
	}
}

// CloseConn closes the session connection being served and arms the
// closed flag: a session starting afterwards returns at once. The
// shutdown path calls it so a station whose Serve returned has
// closed every connection it accepted.
func (g *Gauge) CloseConn() {
	g.connMu.Lock()
	g.closed = true
	c := g.curConn
	g.connMu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// serveConn handles one connection to EOF. Requests end at ETX; an
// ESC byte halts the exchange in progress and discards what came
// before it; a buffer that overflows without ETX closes the
// connection (the console's receive buffer is finite too).
func (g *Gauge) serveConn(c net.Conn) {
	defer func() { _ = c.Close() }()
	g.connMu.Lock()
	if g.closed {
		g.connMu.Unlock()
		return
	}
	g.curConn = c
	g.connMu.Unlock()
	defer func() {
		g.connMu.Lock()
		g.curConn = nil
		g.connMu.Unlock()
	}()
	g.obsMu.Lock()
	g.conns++
	g.obsMu.Unlock()
	defer func() {
		g.obsMu.Lock()
		g.conns--
		g.obsMu.Unlock()
	}()
	r := bufio.NewReader(c)
	var buf []byte
	for {
		if err := c.SetReadDeadline(time.Now().Add(ReadIdleTimeout)); err != nil {
			return
		}
		b, err := r.ReadByte()
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				// the wall-clock idle deadline fired: the
				// silent session drops and the slot frees
				g.notify("idle_timeout")
			}
			return
		}
		g.markActivity()
		if b == ESC {
			buf = buf[:0]
			continue
		}
		buf = append(buf, b)
		if b == ETX {
			g.notify("msg_in")
			if resp := g.Handle(buf); resp != nil {
				if _, err := c.Write(resp); err != nil {
					return
				}
				g.notify("msg_out")
			}
			buf = buf[:0]
			continue
		}
		if len(buf) > maxRequestBuffer {
			g.notify("buffer_overflow")
			return
		}
	}
}

// Handle processes one request frame and returns the response bytes.
// A nil return means the gauge stays silent (a malformed frame). The
// first letter of the function code picks the response format: lower
// case asks for the computer format, upper case for the display
// format. An unrecognized function code gets the fixed error frame.
func (g *Gauge) Handle(request []byte) []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.syncAlarms()
	code, security, data, err := ParseSecuredRequest(request)
	if err != nil {
		return nil
	}
	if g.profile == ProfileTLSHLD {
		return g.handleHLD(code, security, data)
	}
	if data != "" {
		// The implemented inquire and control codes carry no data
		// field; a frame that does is not one of them.
		g.notify("unknown_code")
		return BuildErrorResponse()
	}
	return g.dispatch(code)
}

// dispatch routes the six character function code. The response
// format follows the case of the first letter and the code echoes
// verbatim; the dispatch itself is case insensitive. An unknown code
// gets the fixed error frame.
func (g *Gauge) dispatch(code string) []byte {
	computer := code[0] >= 'a' && code[0] <= 'z'
	if resp := g.answer(upperCode(code), computer); resp != nil {
		return resp
	}
	g.notify("unknown_code")
	return BuildErrorResponse()
}

// upperCode uppercases the function letter and leaves the rest alone
// (the tank and relay numbers are already digits).
func upperCode(code string) string {
	if code[0] >= 'a' && code[0] <= 'z' {
		return string(code[0]-'a'+'A') + code[1:]
	}
	return code
}

// answer builds the response for a known function code in the
// requested format, or nil when the code is not one the gauge
// answers. The in-tank reports carry a two digit selector: 00 selects
// every tank, any other number selects that tank.
func (g *Gauge) answer(upper string, computer bool) []byte {
	code := upperLower(upper, computer)
	packed := func(data string, display []string) []byte {
		if computer {
			return BuildResponse(code, data)
		}
		return BuildDisplayResponse(code, string(buildDisplay(display)))
	}
	switch upper {
	case "I10100":
		return packed(g.systemStatusData(), g.systemStatusDisplay())
	case "I10300":
		return packed(g.systemIDData(), g.systemIDDisplay())
	case "I11100":
		return packed(g.alarmHistoryData(true),
			g.alarmHistoryDisplay("PRIORITY ALARM HISTORY REPORT", true))
	case "I11200":
		return packed(g.alarmHistoryData(false),
			g.alarmHistoryDisplay("NON PRIORITY ALARM HISTORY REPORT", false))
	case "I11300":
		return packed(g.activeAlarmsData(), g.activeAlarmsDisplay())
	case "I11400":
		return packed(g.clearedAlarmsData(), g.clearedAlarmsDisplay())
	case "S00100":
		g.coldStart()
		return packed(FormatDate(g.clk.Now()), []string{g.displayDateLine()})
	case "S00300":
		g.alarmReset()
		return packed(FormatDate(g.clk.Now()), []string{g.displayDateLine()})
	}
	if len(upper) == 6 {
		if selector, err := strconv.Atoi(upper[4:6]); err == nil {
			switch upper[:4] {
			case "I201":
				return packed(g.inventoryData(selector), g.inventoryDisplay())
			case "I202":
				return packed(g.deliveryData(selector), g.deliveryDisplay())
			case "I204":
				return packed(g.shiftData(selector), g.shiftDisplay())
			case "I205":
				return packed(g.tankStatusData(selector), g.tankStatusDisplay())
			case "I206":
				return packed(g.tankAlarmHistoryData(selector), g.tankAlarmHistoryDisplay())
			case "I231":
				return packed(g.fullInventoryData(selector), g.fullInventoryDisplay())
			case "I406":
				return packed(g.relayStatusData(), g.relayStatusDisplay())
			}
		}
	}
	return nil
}

// upperLower restores the case the request carried: computer format
// answers echo the lower case letter, display format the upper case.
func upperLower(upper string, computer bool) string {
	if computer {
		return string(upper[0]-'A'+'a') + upper[1:]
	}
	return upper
}

// displayDateLine is the first line of every display format response:
// two spaces, the date and the wall clock time.
func (g *Gauge) displayDateLine() string {
	return "  " + g.clk.Now().Format("01-02-06 15:04")
}
