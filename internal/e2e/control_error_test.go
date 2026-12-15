// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"encoding/json"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// controlRaw issues one control-plane request WITHOUT the success
// assertion: the error table must observe failing answers, which
// the happy-path helper refuses by design (audit round 3, finding 2).
func controlRaw(t *testing.T, st *app.Station, method, path string, body any) (int, map[string]any) {
	t.Helper()
	r := st.ControlRouter()
	raw, _ := json.Marshal(body)
	var status int
	var out any
	if method == "GET" {
		status, out = r.Get(path, "")
	} else {
		status, out = r.Post(path, raw, "")
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return status, m
}

func errCode(t *testing.T, body map[string]any) string {
	t.Helper()
	e, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("want an error body, got %v", body)
	}
	return e["code"].(string)
}

// TestControlErrorSurface pins the documented error contract (400
// bad input, 404 unknown path or resource, the device-message
// rejection) and the endpoints no e2e test observed before:
// GET /station, /faults, /scenarios, /snapshots, /recordings,
// POST /scenarios, POST /reset without a snapshot id.
func TestControlErrorSurface(t *testing.T) {
	st, stop := boot(t)
	defer stop()

	status, body := controlRaw(t, st, "GET", "/nope", nil)
	if status != 404 || errCode(t, body) != "not_found" {
		t.Fatalf("GET /nope: status %d, body %v", status, body)
	}

	status, body = controlRaw(t, st, "POST", "/actions", contract.Action{Type: "request.get_status"})
	if status != 400 {
		t.Fatalf("device message on /actions: status %d", status)
	}
	if e, _ := body["error"].(map[string]any); e["code"] != "bad_request" ||
		e["message"] != "device messages are not control actions" {
		t.Fatalf("device message: %v", body)
	}

	status, _ = controlRaw(t, st, "POST", "/actions", "not an object")
	if status != 400 {
		t.Fatalf("malformed action: status %d", status)
	}

	speed := 200.0
	status, _ = controlRaw(t, st, "POST", "/clock", contract.ClockInput{Speed: &speed})
	if status != 400 {
		t.Fatalf("speed 200: status %d", status)
	}

	status, body = controlRaw(t, st, "POST", "/scenarios", map[string]any{"name": "nope"})
	if status != 404 || errCode(t, body) != "not_found" {
		t.Fatalf("unknown scenario: status %d, body %v", status, body)
	}

	status, body = controlRaw(t, st, "POST", "/reset", contract.ResetInput{SnapshotID: "nope"})
	if status != 404 || errCode(t, body) != "not_found" {
		t.Fatalf("unknown snapshot: status %d, body %v", status, body)
	}

	for _, tc := range []struct {
		path string
		key  string
	}{
		{"/station", "fuelling_points"},
		{"/faults", "faults"},
		{"/scenarios", "scenarios"},
		{"/snapshots", "snapshots"},
		{"/recordings", "recording"},
	} {
		status, body = controlRaw(t, st, "GET", tc.path, nil)
		if status != 200 {
			t.Fatalf("GET %s: status %d", tc.path, status)
		}
		if _, ok := body[tc.key]; !ok {
			t.Fatalf("GET %s: want key %s, got %v", tc.path, tc.key, body)
		}
	}

	status, body = controlRaw(t, st, "POST", "/scenarios", map[string]any{"name": "golden"})
	if status != 200 || body["started"] != "golden" {
		t.Fatalf("start golden: status %d, body %v", status, body)
	}

	status, body = controlRaw(t, st, "POST", "/reset", contract.ResetInput{})
	if status != 200 || body["restored"] != true {
		t.Fatalf("reset to initial: status %d, body %v", status, body)
	}
	if _, ok := body["clock_nanos"]; !ok {
		t.Fatalf("reset to initial: want clock_nanos, got %v", body)
	}

	status, _ = controlRaw(t, st, "POST", "/snapshots", map[string]any{})
	if status != 200 {
		t.Fatalf("snapshot: status %d", status)
	}
}
