// SPDX-License-Identifier: Apache-2.0
// Package oplog is the operation log: JSON lines on stderr with a
// wall-clock ts, a level, a msg and sorted fields. A nil Logger is
// silent, so library code and tests need no log wiring; the cli
// wires stderr. The log is operational telemetry, never transcript
// data: nothing here reads the virtual clock.
package oplog

import (
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// Logger writes one JSON object per event.
type Logger struct {
	w  io.Writer
	mu sync.Mutex
}

// New builds a logger on w (os.Stderr in the cli).
func New(w io.Writer) *Logger { return &Logger{w: w} }

// Log writes one line: ts (wall clock, wire layout), level, msg and
// the fields. A nil logger is silent; a nil or empty fields map
// writes ts, level and msg alone. encoding/json sorts map keys, so
// every line carries its fields in sorted order.
func (l *Logger) Log(level, msg string, fields map[string]any) {
	if l == nil {
		return
	}
	line := map[string]any{
		"ts":    time.Now().UTC().Format(contract.TsLayout),
		"level": level,
		"msg":   msg,
	}
	for k, v := range fields {
		line[k] = v
	}
	b, err := json.Marshal(line)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.w.Write(append(b, '\n'))
}
