// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/app"
	"github.com/sulthonzh/forecourt-sim/internal/contract"
)

// controlOnlyTypes are the action types that live only on the control
// plane: no device-port dispatch table knows them.
var controlOnlyTypes = []string{
	"delivery", "tag_read", "fill_zero", "keypad_preset", "set_fill_mode",
	"card_inserted", "payment_outcome", "qr_scan",
}

// deviceFingerprint snapshots the state the device surfaces could
// move: fuelling points, dispensers, tanks, payment terminal, printer.
func deviceFingerprint(t *testing.T, st *app.Station) string {
	t.Helper()
	b, err := json.Marshal(control(t, st, "GET", "/devices", nil))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestControlOnlyTypesRejectedOnDeviceSockets: every control-only
// action type is unknown on the fcc, dispenser and payment TCP
// sockets, and the rejected frames leave the station state untouched.
func TestControlOnlyTypesRejectedOnDeviceSockets(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	addrs := st.Addresses()

	before := deviceFingerprint(t, st)

	for _, port := range []string{"fcc", "dispenser", "payment"} {
		c := dial(t, addrs[port])
		for i, actionType := range controlOnlyTypes {
			resp := c.request(fmt.Sprintf("sep-%s-%d", port, i), "request."+actionType, map[string]any{})
			var rd contract.ResponseData
			decodeData(t, resp, &rd)
			if rd.OK || rd.Error == nil || rd.Error.Code != "unknown_type" {
				t.Fatalf("request.%s on %s: %+v", actionType, port, rd)
			}
		}
		c.conn.Close()
	}

	if after := deviceFingerprint(t, st); after != before {
		t.Fatal("control-only types on device sockets must not move the station state")
	}
}

// TestControlListenerAnswersRealHTTP: the control plane serves real
// HTTP on its listener address, not only the in-process router.
func TestControlListenerAnswersRealHTTP(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	addr := st.Addresses()["control"]

	clockState := func() contract.ClockState {
		t.Helper()
		resp, err := http.Get("http://" + addr + "/clock")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("GET /clock: status %d", resp.StatusCode)
		}
		var cs contract.ClockState
		if err := json.NewDecoder(resp.Body).Decode(&cs); err != nil {
			t.Fatal(err)
		}
		return cs
	}

	cs := clockState()
	advance, _ := json.Marshal(map[string]any{"advance_ms": 1000})
	hresp, err := http.Post("http://"+addr+"/clock", "application/json", strings.NewReader(string(advance)))
	if err != nil {
		t.Fatal(err)
	}
	defer hresp.Body.Close()
	if hresp.StatusCode != 200 {
		t.Fatalf("POST /clock: status %d", hresp.StatusCode)
	}
	if after := clockState(); after.Nanos != cs.Nanos+int64(1000*time.Millisecond) {
		t.Fatalf("the real listener must advance the clock: before %d, after %d", cs.Nanos, after.Nanos)
	}
}

// bootAll boots a manual station with every listener on an ephemeral
// port, the opt-in gauge and fleet controller included.
func bootAll(t *testing.T) (*app.Station, func()) {
	t.Helper()
	dir := t.TempDir()
	opts := app.Options{
		ClockMode: "manual", Seed: 2027, Speed: 1.0, DataDir: dir,
		Listen: app.Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0",
			Payment: "127.0.0.1:0", Printer: "127.0.0.1:0",
			Control: "127.0.0.1:0", ATG: "127.0.0.1:0", FSC: "127.0.0.1:0",
		},
	}
	st, err := app.Load("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 7 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return st, func() {
		cancel()
		<-done
	}
}

// TestPlaneOnlyTypesRejectedOnDeviceSockets: the metrics and rate
// limit concerns live only on the control plane: their request types
// answer unknown_type on the fcc, dispenser and payment sockets and
// leave the station fingerprint unchanged.
func TestPlaneOnlyTypesRejectedOnDeviceSockets(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	addrs := st.Addresses()

	before := deviceFingerprint(t, st)
	for _, port := range []string{"fcc", "dispenser", "payment"} {
		c := dial(t, addrs[port])
		for i, planeType := range []string{"get_metrics", "metrics", "rate_limit"} {
			resp := c.request(fmt.Sprintf("sep3-%s-%d", port, i), "request."+planeType, map[string]any{})
			var rd contract.ResponseData
			decodeData(t, resp, &rd)
			if rd.OK || rd.Error == nil || rd.Error.Code != "unknown_type" {
				t.Fatalf("request.%s on %s: %+v", planeType, port, rd)
			}
		}
		c.conn.Close()
	}
	if after := deviceFingerprint(t, st); after != before {
		t.Fatal("plane-only types on device sockets must not move the station state")
	}
}

// TestRawMetricsRequestOnEveryDevicePort: a raw HTTP GET /metrics on
// every device port never answers forecourt_sim_ metric bytes: the
// device ports speak their own wire formats and no control plane.
func TestRawMetricsRequestOnEveryDevicePort(t *testing.T) {
	st, stop := bootAll(t)
	defer stop()
	addrs := st.Addresses()
	for _, port := range []string{"fcc", "dispenser", "payment", "printer", "atg", "fsc"} {
		c := dial(t, addrs[port])
		if _, err := c.conn.Write([]byte("GET /metrics HTTP/1.0\r\n\r\n")); err != nil {
			t.Fatalf("%s: write: %v", port, err)
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		var got []byte
		buf := make([]byte, 512)
		for {
			n, err := c.conn.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil {
				break
			}
		}
		if strings.Contains(string(got), "forecourt_sim_") {
			t.Fatalf("%s answered metric bytes: %q", port, got)
		}
		c.conn.Close()
	}
}

// TestThreeHundredFccMessagesAllAnswered: the device listeners carry
// no request rate limit: three hundred controller requests in one
// second all answer.
func TestThreeHundredFccMessagesAllAnswered(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	c := dialSub(t, st, st.Addresses()["fcc"])
	start := time.Now()
	for i := 0; i < 300; i++ {
		resp := c.request(fmt.Sprintf("burst-%d", i), "request.get_station", map[string]any{})
		var rd contract.ResponseData
		decodeData(t, resp, &rd)
		if !rd.OK {
			t.Fatalf("request %d must answer: %+v", i, rd.Error)
		}
	}
	if elapsed := time.Since(start); elapsed > burstBound {
		t.Fatalf("300 loopback requests took %v; the burst is not a %v burst", elapsed, burstBound)
	}
	c.conn.Close()
}
