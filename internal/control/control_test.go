// SPDX-License-Identifier: Apache-2.0
package control_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/control"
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

// TestRouterMetricsRoute: GET /metrics answers the Metrics callback's
// bytes as Prometheus text; the route is answered in ServeHTTP before
// Get, so Get("/metrics") stays 404 and POST /metrics is 404 too.
func TestRouterMetricsRoute(t *testing.T) {
	notFound := func(path string) (int, any) {
		return control.StatusNotFound, control.ErrorBody("not_found", "no such endpoint "+path)
	}
	r := &control.Router{
		Get:     func(path, rid string) (int, any) { return notFound(path) },
		Post:    func(path string, body []byte, rid string) (int, any) { return notFound(path) },
		Metrics: func() []byte { return []byte("# HELP x h\n# TYPE x counter\nx 1\n") },
	}
	if status, _ := r.Get("/metrics", ""); status != 404 {
		t.Fatalf("Get(\"/metrics\") must stay 404, got %d", status)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /metrics: status %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/plain") || !strings.Contains(got, "0.0.4") {
		t.Fatalf("GET /metrics content type must be Prometheus text: %q", got)
	}
	if got := rec.Body.String(); got != "# HELP x h\n# TYPE x counter\nx 1\n" {
		t.Fatalf("GET /metrics body: %q", got)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("POST", "/metrics", nil))
	if rec.Code != 404 {
		t.Fatalf("POST /metrics must be 404, got %d", rec.Code)
	}
}

// TestRouterObserveLabels: every answered request reports its route
// label, method and status: named routes, root for the index, other
// for unknown paths, metrics for the scrape, 429 for a rejected
// request, and any method but GET and POST folds to other for the
// method label.
func TestRouterObserveLabels(t *testing.T) {
	var seen []string
	r := &control.Router{
		Get: func(path, rid string) (int, any) {
			switch path {
			case "/healthz", "/":
				return control.StatusOK, map[string]any{"ok": true}
			}
			return control.StatusNotFound, control.ErrorBody("not_found", "no such endpoint")
		},
		Post: func(path string, body []byte, rid string) (int, any) {
			switch path {
			case "/actions":
				return control.StatusBadRequest, control.ErrorBody("bad_request", "x")
			}
			return control.StatusNotFound, control.ErrorBody("not_found", "no such endpoint")
		},
		Metrics: func() []byte { return []byte("") },
		Observe: func(endpoint, method string, status int) {
			seen = append(seen, fmt.Sprintf("%s %s %d", endpoint, method, status))
		},
	}
	_, tick := newFakeClock()
	r.Limit = control.NewLimiter(2, tick)
	// one request per fresh address (its own connection bucket);
	// the one repeated address spends its burst and meets 429
	port := 1000
	req := func(method, path string) *http.Request {
		rq := httptest.NewRequest(method, path, nil)
		port++
		rq.RemoteAddr = fmt.Sprintf("192.0.2.1:%d", port)
		return rq
	}
	over := httptest.NewRequest("GET", "/healthz", nil)
	r.ServeHTTP(httptest.NewRecorder(), over)
	r.ServeHTTP(httptest.NewRecorder(), over)
	r.ServeHTTP(httptest.NewRecorder(), over)
	r.ServeHTTP(httptest.NewRecorder(), req("GET", "/healthz"))
	r.ServeHTTP(httptest.NewRecorder(), req("POST", "/actions"))
	r.ServeHTTP(httptest.NewRecorder(), req("GET", "/nope"))
	r.ServeHTTP(httptest.NewRecorder(), req("GET", "/"))
	r.ServeHTTP(httptest.NewRecorder(), req("GET", "/metrics"))
	r.ServeHTTP(httptest.NewRecorder(), req("POST", "/metrics"))
	// net/http accepts any token as a method: a junk method folds to
	// other instead of growing the method label series
	r.ServeHTTP(httptest.NewRecorder(), req("JUNK", "/healthz"))
	want := []string{
		"healthz GET 200",
		"healthz GET 200",
		"healthz GET 429",
		"healthz GET 200",
		"actions POST 400",
		"other GET 404",
		"root GET 200",
		"metrics GET 200",
		"metrics POST 404",
		"healthz other 404",
	}
	if strings.Join(seen, ";") != strings.Join(want, ";") {
		t.Fatalf("observed requests:\nwant %v\ngot  %v", want, seen)
	}
}

// TestHeadJoinsGet: HEAD joins GET in the method switch, so a
// monitor's HEAD probe on any read-only endpoint answers like GET
// (net/http strips the response body itself). POST endpoints keep
// rejecting HEAD through the path dispatch.
func TestHeadJoinsGet(t *testing.T) {
	st, ts := newTestStation(t)
	_ = st
	code, _ := call(t, ts, "HEAD", "/healthz", nil)
	if code != 200 {
		t.Fatalf("HEAD /healthz must answer 200 like GET, got %d", code)
	}
}

// TestRequestIDEchoesOnly: a request carrying X-Request-Id gets the
// same value back on the response header; a request without it gets
// no header (echo-only: the station never mints an id).
func TestRequestIDEchoesOnly(t *testing.T) {
	st, ts := newTestStation(t)
	_ = st
	req := httptest.NewRequest("GET", "/healthz", nil)
	req.Header.Set("X-Request-Id", "rid-e2e-1")
	rec := httptest.NewRecorder()
	ts.Config.Handler.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got != "rid-e2e-1" {
		t.Fatalf("X-Request-Id must echo verbatim, got %q", got)
	}
	req = httptest.NewRequest("GET", "/healthz", nil)
	rec = httptest.NewRecorder()
	ts.Config.Handler.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got != "" {
		t.Fatalf("a request without X-Request-Id must not grow one, got %q", got)
	}
}

// TestTooLargeBodyAnswers413: a body past the 1 MiB cap answers HTTP
// 413 with the frozen bad_request body code (status only: no new
// wire code).
func TestTooLargeBodyAnswers413(t *testing.T) {
	st, ts := newTestStation(t)
	_ = st
	big := strings.Repeat("x", (1<<20)+10)
	req := httptest.NewRequest("POST", "/actions", strings.NewReader(big))
	rec := httptest.NewRecorder()
	ts.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("a body past the 1 MiB cap must answer 413, got %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("the 413 answer must still be the JSON error envelope: %v", err)
	}
	if e, ok := body["error"].(map[string]any); !ok || e["code"] != "bad_request" {
		t.Fatalf("the 413 body keeps the frozen bad_request code: %v", body)
	}
}
