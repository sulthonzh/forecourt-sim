package control_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

func newTestStation(t *testing.T) (*app.Station, *httptest.Server) {
	t.Helper()
	opts := app.Options{ClockMode: "manual", Seed: 2027, Speed: 1.0}
	st, err := app.Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(st.ControlRouter())
	t.Cleanup(ts.Close)
	return st, ts
}

func call(t *testing.T, ts *httptest.Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var reqBody []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reqBody = b
	}
	req := httptest.NewRequest(method, path, bytesReader(reqBody))
	rec := httptest.NewRecorder()
	ts.Config.Handler.ServeHTTP(rec, req)
	var out map[string]any
	if len(rec.Body.Bytes()) > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec.Code, out
}

func TestControlEndpoints(t *testing.T) {
	st, ts := newTestStation(t)
	_ = st

	// healthz
	code, body := call(t, ts, "GET", "/healthz", nil)
	if code != 200 || body["ok"] != true {
		t.Fatalf("healthz: %d %v", code, body)
	}

	// station
	code, body = call(t, ts, "GET", "/station", nil)
	if code != 200 {
		t.Fatalf("station: %d", code)
	}
	fps := body["fuelling_points"].([]any)
	if len(fps) != 4 {
		t.Fatalf("want 4 fuelling points, got %d", len(fps))
	}

	// clock advance
	before := clockNanos(t, ts)
	advanceMS := int64(1000)
	code, body = call(t, ts, "POST", "/clock", contract.ClockInput{AdvanceMS: &advanceMS})
	if code != 200 {
		t.Fatalf("clock: %d", code)
	}
	if nanos(t, body["nanos"]) != before+1000000000 {
		t.Fatalf("advance by 1000 ms must move nanos by 1e9: %v", body["nanos"])
	}

	// nozzle_up action and devices
	code, body = call(t, ts, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	if code != 200 || body["accepted"] != true {
		t.Fatalf("action: %d %v", code, body)
	}
	_, body = call(t, ts, "GET", "/devices", nil)
	fps = body["fuelling_points"].([]any)
	fp1 := fps[0].(map[string]any)
	if fp1["state"] != "NOZZLE" {
		t.Fatalf("FP1 must be NOZZLE after nozzle_up: %v", fp1["state"])
	}
	tanks := body["tanks"].([]any)
	if len(tanks) != 3 {
		t.Fatalf("devices must list the tanks: %v", body)
	}

	// faults
	code, body = call(t, ts, "POST", "/faults", contract.Fault{Type: "gauge_stale", On: true})
	if code != 200 {
		t.Fatalf("faults: %d", code)
	}
	faults := body["faults"].(map[string]any)
	if faults["gauge_stale"] != true {
		t.Fatalf("gauge_stale must be on: %v", faults)
	}

	// snapshots and reset restore the clock and the tank stock
	code, body = call(t, ts, "POST", "/snapshots", map[string]any{"name": "s1"})
	if code != 200 {
		t.Fatalf("snapshots: %d", code)
	}
	id := body["id"].(string)
	// drain T1 below the snapshot stock
	vol := contract.VolumeML(10000)
	call(t, ts, "POST", "/actions", contract.Action{Type: "delivery", Tank: "T1", VolumeML: &vol})
	advance := int64(2000)
	call(t, ts, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	code, _ = call(t, ts, "POST", "/reset", contract.ResetInput{SnapshotID: id})
	if code != 200 {
		t.Fatalf("reset: %d", code)
	}
	_, body = call(t, ts, "GET", "/clock", nil)
	if nanos(t, body["nanos"]) != before+1000000000 {
		t.Fatalf("reset must restore the clock nanos: %v", body["nanos"])
	}
	_, body = call(t, ts, "GET", "/devices", nil)
	tanks = body["tanks"].([]any)
	t1 := tanks[0].(map[string]any)
	if nanos(t, t1["stock_ml"]) != 20000000 {
		t.Fatalf("reset must restore the tank stock: %v", t1["stock_ml"])
	}
	// the snapshot list reports
	code, body = call(t, ts, "GET", "/snapshots", nil)
	if code != 200 || body["snapshots"].([]any) == nil {
		t.Fatalf("snapshot list: %d %v", code, body)
	}

	// scenarios list and start
	code, body = call(t, ts, "GET", "/scenarios", nil)
	if code != 200 || body["scenarios"].([]any)[0] != "golden" {
		t.Fatalf("scenarios: %d %v", code, body)
	}
	code, body = call(t, ts, "POST", "/scenarios", map[string]any{"name": "golden"})
	if code != 200 || body["started"] != "golden" {
		t.Fatalf("start scenario: %d %v", code, body)
	}

	// recordings and oracle endpoints exist
	if code, _ = call(t, ts, "GET", "/recordings", nil); code != 200 {
		t.Fatal("recordings endpoint")
	}
	code, body = call(t, ts, "GET", "/oracle", nil)
	if code != 200 || body["tanks"].([]any) == nil {
		t.Fatalf("oracle: %d %v", code, body)
	}

	// unknown path -> 404 with the error envelope
	code, body = call(t, ts, "GET", "/nope", nil)
	if code != 404 || body["error"] == nil {
		t.Fatalf("unknown path: %d %v", code, body)
	}

	// a device-interface type is not a control action
	code, body = call(t, ts, "POST", "/actions", map[string]any{"type": "request.authorise"})
	if code != 400 || body["error"] == nil {
		t.Fatalf("device type on the control plane: %d %v", code, body)
	}
}

func clockNanos(t *testing.T, ts *httptest.Server) int64 {
	t.Helper()
	_, body := call(t, ts, "GET", "/clock", nil)
	return nanos(t, body["nanos"])
}

func nanos(t *testing.T, v any) int64 {
	t.Helper()
	switch n := v.(type) {
	case float64:
		return int64(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	t.Fatalf("not a number: %v (%T)", v, v)
	return 0
}

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }
