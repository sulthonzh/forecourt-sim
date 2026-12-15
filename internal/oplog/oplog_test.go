// SPDX-License-Identifier: Apache-2.0
package oplog_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/oplog"
)

// TestLogLineShape: one JSON object per line carrying the wall-clock
// ts (wire layout), the level, the msg and the fields, with every key
// of the line in sorted order.
func TestLogLineShape(t *testing.T) {
	var buf bytes.Buffer
	l := oplog.New(&buf)
	l.Log("info", "fault_set", map[string]any{"fault": "fcc_mute", "on": true})
	l.Log("warn", "connection_shed", nil)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %d: %q", len(lines), buf.String())
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("line 1: %v", err)
	}
	if first["level"] != "info" || first["msg"] != "fault_set" ||
		first["fault"] != "fcc_mute" || first["on"] != true {
		t.Fatalf("line 1 fields: %v", first)
	}
	ts, ok := first["ts"].(string)
	if !ok {
		t.Fatalf("line 1 ts: %v", first["ts"])
	}
	if _, err := time.Parse(contract.TsLayout, ts); err != nil {
		t.Fatalf("ts must be the wire layout with a wall clock stamp: %v", err)
	}
	// sorted keys: fault < level < msg < on < ts
	wantPrefix := `{"fault":"fcc_mute","level":"info","msg":"fault_set","on":true,"ts":"`
	if !strings.HasPrefix(lines[0], wantPrefix) {
		t.Fatalf("line 1 must carry sorted keys, got %q", lines[0])
	}
	var second map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("line 2: %v", err)
	}
	if second["level"] != "warn" || second["msg"] != "connection_shed" {
		t.Fatalf("line 2 fields: %v", second)
	}
	if len(second) != 3 {
		t.Fatalf("a nil fields map writes ts, level and msg alone: %v", second)
	}
}

// TestNilLoggerIsSilent: a nil logger (the library default) drops
// every event without panicking.
func TestNilLoggerIsSilent(t *testing.T) {
	var l *oplog.Logger
	l.Log("info", "station_listening", map[string]any{"listeners": 5})
	if l != nil {
		t.Fatal("the zero logger must stay nil")
	}
}
