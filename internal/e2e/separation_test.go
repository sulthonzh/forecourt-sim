package e2e_test

import (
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
