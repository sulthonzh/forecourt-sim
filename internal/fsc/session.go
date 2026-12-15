// SPDX-License-Identifier: Apache-2.0
package fsc

import (
	"strings"
	"time"
)

// The terminal session: one connection to the command line port. The
// session walks the login gates of the guide, tracks its privilege
// against the virtual clock and paces the computer format streams.

type sessionState int

const (
	statePassword sessionState = iota // the remote access gate
	stateMain                         // the main password gate behind HELLO
	stateNormal                       // logged in, the normal prompt
	statePriv                         // logged in privileged
	stateCF                           // a computer format stream is in progress
)

// Session is one command line session. The login lockout it answers
// for lives on the controller: the suspension is device wide.
type Session struct {
	ctrl   *Controller
	path   string
	state  sessionState
	last   time.Time // the last typed line, virtual time
	stream *cfStream
	cfBack sessionState // the state the stream returns to
	closed bool
}

// newSession opens a session on the controller: the ethernet and
// modem paths start at the remote password gate, the direct path is
// already logged in.
func (c *Controller) newSession() *Session {
	s := &Session{ctrl: c, path: c.o.Path, last: c.clk.Now()}
	if s.path == "direct" {
		s.state = stateNormal
	} else {
		s.state = statePassword
	}
	return s
}

// greeting is the bytes the connection receives before any input: the
// remote gate asks for the password, a logged in direct connection
// sees its prompt.
func (s *Session) greeting() []byte {
	if s.state == statePassword {
		return []byte("Password: ")
	}
	return []byte(s.prompt())
}

// atPriv reports whether the session holds the privileged prompt.
func (s *Session) atPriv() bool { return s.state == statePriv }

// prompt is the current prompt string of the session path.
func (s *Session) prompt() string {
	if s.state == statePriv || (s.state == stateCF && s.cfBack == statePriv) {
		return privPrompt(s.path)
	}
	return normalPrompt(s.path)
}

func normalPrompt(path string) string {
	switch path {
	case "modem":
		return "r>"
	case "direct":
		return ">"
	}
	return "l>"
}

func privPrompt(path string) string {
	switch path {
	case "modem":
		return "R>"
	case "direct":
		return "P>"
	}
	return "L>"
}

// Feed processes one received line and returns the bytes to answer
// with. The echo precedes every answer when enabled, except inside a
// computer format stream: that exchange is machine paced, the stream
// steps carry the record bytes alone. The lockout and the idle
// privilege drop are measured on the virtual clock; the lockout is
// controller state, so every connection on the port meets it.
func (s *Session) Feed(line string) []byte {
	if s.closed {
		return nil
	}
	now := s.ctrl.clk.Now()
	s.ctrl.expireLockout(now)
	if s.state == statePriv && now.Sub(s.last) >= idleDropAfter {
		s.state = stateNormal
	}
	s.last = now
	inStream := s.state == stateCF
	answer := s.dispatch(line)
	if !s.ctrl.o.Echo || inStream {
		return answer
	}
	out := make([]byte, 0, len(line)+2+len(answer))
	out = append(out, line...)
	out = append(out, '\r', '\n')
	return append(out, answer...)
}

// dispatch routes the line to the active state machine.
func (s *Session) dispatch(line string) []byte {
	switch s.state {
	case statePassword:
		return s.feedPassword(line, s.ctrl.remotePassword(), false)
	case stateMain:
		return s.feedPassword(line, s.ctrl.mainPassword(), true)
	case stateCF:
		return s.feedCF(line)
	}
	return s.feedCommand(line)
}

// feedPassword checks one password entry. The comparison is case
// sensitive; the sixth consecutive failure suspends logins on the
// port until the virtual clock passes the suspension end.
func (s *Session) feedPassword(line, password string, privileged bool) []byte {
	if s.ctrl.lockedOut() {
		return []byte("LOGIN SUSPENDED FOR 30 MINUTES\r\n")
	}
	if line == password {
		s.ctrl.clearFailures()
		if privileged {
			s.state = statePriv
		} else {
			s.state = stateNormal
		}
		return []byte(s.prompt())
	}
	if s.ctrl.countFailure() >= lockoutFailures {
		return []byte("LOGIN SUSPENDED FOR 30 MINUTES\r\n")
	}
	return []byte("Password: ")
}

// feedCommand dispatches one line at a logged in prompt.
func (s *Session) feedCommand(line string) []byte {
	up := strings.ToUpper(strings.TrimSpace(line))
	if up == "" {
		return []byte(s.prompt())
	}
	switch up {
	case "BYE":
		s.closed = true
		return []byte("LOGOUT\r\n")
	case "HELLO":
		if s.atPriv() {
			return []byte(s.prompt())
		}
		s.state = stateMain
		return []byte("Password: ")
	}
	if !s.atPriv() && !isShowWord(up) {
		// SHOW works at the normal prompt; every other command,
		// the computer format included, needs the privileged prompt
		return []byte("PRIVILEGED ACCESS REQUIRED\r\n" + s.prompt())
	}
	return s.ctrl.command(s, line)
}

// isShowWord reports whether the line opens with the SHOW command or
// its abbreviation.
func isShowWord(up string) bool {
	return up == "SHOW" || up == "SH" ||
		strings.HasPrefix(up, "SHOW ") || strings.HasPrefix(up, "SH ")
}

// feedCF paces the computer format stream. When the stream closes the
// session returns to the prompt it streamed from; the next command
// answer carries the prompt again.
func (s *Session) feedCF(line string) []byte {
	out := s.stream.step(line)
	if s.stream.done {
		s.state = s.cfBack
	}
	return []byte(out)
}

// startCF hands the session a paced stream: the command answer carries
// the header and the first record, the pacing continues on the
// computer's CRLF lines until // closes the stream or X aborts it.
// A stream with no records closes inside this call and the session
// never leaves its prompt state.
func (s *Session) startCF(stream *cfStream) []byte {
	s.stream = stream
	s.cfBack = s.state
	s.state = stateCF
	out := []byte(stream.step(""))
	if stream.done {
		s.state = s.cfBack
	}
	return out
}
