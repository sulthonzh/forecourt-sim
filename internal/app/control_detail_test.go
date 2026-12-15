// SPDX-License-Identifier: Apache-2.0
package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestMalformedControlBodiesCarryBoundedDetail: every control POST
// decoder appends the bounded json parse detail (capped at 120 runes)
// to its message, so an integrator sees which byte failed. The
// snapshots decoder stops discarding its Unmarshal error: a malformed
// snapshots body answers 400 like the other decoders.
func TestMalformedControlBodiesCarryBoundedDetail(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	r := st.ControlRouter()
	for _, tc := range []struct {
		path   string
		prefix string
	}{
		{"/actions", "malformed action: "},
		{"/clock", "malformed clock input: "},
		{"/faults", "malformed fault: "},
		{"/scenarios", "scenarios need a name: "},
		{"/reset", "malformed reset input: "},
		{"/snapshots", "malformed snapshot input: "},
	} {
		status, out := r.Post(tc.path, []byte(`not json`), "")
		if status != 400 {
			t.Fatalf("%s: want 400, got %d", tc.path, status)
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s: body must be JSON: %v", tc.path, err)
		}
		e := m["error"].(map[string]any)
		if e["code"] != "bad_request" {
			t.Fatalf("%s: want the bad_request code, got %v", tc.path, e["code"])
		}
		msg := e["message"].(string)
		if !strings.HasPrefix(msg, tc.prefix) {
			t.Fatalf("%s: the message must carry the bounded parse detail (prefix %q), got %q", tc.path, tc.prefix, msg)
		}
		if n := len([]rune(strings.TrimPrefix(msg, tc.prefix))); n > 120 {
			t.Fatalf("%s: the parse detail must stay bounded at 120 runes, got %d", tc.path, n)
		}
	}
	// a nameless but well-formed scenarios body keeps the plain
	// message (the detail belongs to the parse failure only)
	status, out := r.Post("/scenarios", []byte(`{}`), "")
	if status != 400 {
		t.Fatalf("nameless scenarios: want 400, got %d", status)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if e := m["error"].(map[string]any); e["message"] != "scenarios need a name" {
		t.Fatalf("a nameless scenarios body keeps the plain message: %v", e)
	}
}

// TestCorruptDispenserPayloadIsBadRequest: dispOf surfaces the
// decoder error as bad_request (the plane's other decoders answer
// bad_request for a corrupt payload); a misleading not_found is a
// bug. The envelope targets get_totals, a dispenser-known type, so
// only the decode failure can produce the answer.
func TestCorruptDispenserPayloadIsBadRequest(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	mem := server.NewConnMemory()
	env := contract.Envelope{
		V: 1, Type: "request.get_totals", ID: "corrupt-1",
		Ts:   "2027-01-01T00:00:00.000Z",
		Data: json.RawMessage(`{"nozzle":`),
	}
	resp, _ := st.Dispense(env, mem)
	if resp == nil {
		t.Fatal("Dispense returned no response")
	}
	assertCode(t, *resp, "corrupt-1", "bad_request")
}
