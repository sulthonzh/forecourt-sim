// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/server"
)

// TestStalledSubscriberIsDropped: a subscriber that never reads is
// dropped by the write deadline, while the healthy subscriber
// keeps receiving events and the fill completes (audit round 3,
// finding 3: before the deadline one wedged client stopped the
// event drain, the flow ticker and the actions with it).
func TestStalledSubscriberIsDropped(t *testing.T) {
	orig := server.WriteTimeout
	server.WriteTimeout = 300 * time.Millisecond
	t.Cleanup(func() { server.WriteTimeout = orig })

	st, stop := boot(t)
	defer stop()
	addrs := st.Addresses()

	healthy := dialSub(t, st, addrs["fcc"])

	// the wedged subscriber: a tiny receive window and no reads
	// (the plan's literal callback returned an error; the stdlib
	// RawConn.Control takes func(fd uintptr) with no return)
	wedgedDial := net.Dialer{Control: func(network, address string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 2048)
		})
	}}
	wc, err := wedgedDial.Dial("tcp", addrs["fcc"])
	if err != nil {
		t.Fatal(err)
	}
	defer wc.Close()
	deadline := time.Now().Add(3 * time.Second)
	for st.FCC().SubscriberCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the wedged subscriber did not register")
		}
		time.Sleep(2 * time.Millisecond)
	}

	// pump events until the wedged subscriber is dropped: every
	// request.set_price through the healthy client broadcasts one
	// price_changed to every subscriber (fcc.go: the handler
	// writes the response first, then emitToSinks writes the
	// event to each sink). The wedged one's kernel buffers fill,
	// its next write blocks past the deadline and the server
	// closes it. One fill alone does NOT emit enough bytes for
	// that (about 5 KB against roughly 200 KB of loopback
	// buffer), so the pump is the load. request() reads the
	// response, readEventAny() consumes the broadcast, keeping
	// the healthy side's buffer empty; the request ids are unique
	// because the per-connection idempotency memory caches
	// repeated ids.
	pumpDeadline := time.Now().Add(30 * time.Second)
	for i := 0; st.FCC().SubscriberCount() > 1; i++ {
		if time.Now().After(pumpDeadline) {
			t.Fatal("the wedged subscriber was not dropped within the pump budget")
		}
		// dial() stamps a 10 second socket deadline on the client;
		// refresh it every round so a slow fill of the kernel
		// buffers cannot expire it mid-pump (gate round 2 note)
		_ = healthy.conn.SetDeadline(time.Now().Add(10 * time.Second))
		healthy.request(fmt.Sprintf("p%d", i), "request.set_price",
			contract.PriceData{ProductID: "GAS95", UnitPriceMinor: 10000})
		healthy.readEventAny()
	}

	// one fill: the healthy subscriber must still see the
	// transaction arrive
	auth := contract.AuthoriseData{
		FuellingPoint: "FP1", Nozzle: "FP1.1", UserID: "cashier-1",
		Preset: &contract.Preset{Kind: "volume", VolumeML: volumePtr(10000)},
	}
	resp := healthy.request("r1", "request.authorise", auth)
	var rd contract.ResponseData
	decodeData(t, resp, &rd)
	if !rd.OK {
		t.Fatalf("authorise: %+v", rd.Error)
	}
	control(t, st, "POST", "/actions", contract.Action{Type: "nozzle_up", FuellingPoint: "FP1"})
	advance := int64(20000)
	control(t, st, "POST", "/clock", contract.ClockInput{AdvanceMS: &advance})
	for {
		env := healthy.readEventAny()
		if env.Type == "event.transaction" {
			break
		}
	}

	// the wedged connection is dropped: every buffered byte
	// drains and the read side ends at a clean end-of-file
	// instead of blocking forever (a single small read would
	// succeed on the backlog, so drain all of it)
	_ = wc.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.Copy(io.Discard, wc); err != nil {
		if os.IsTimeout(err) {
			t.Fatalf("the wedged subscriber was never dropped: %v", err)
		}
		// a reset also proves the server closed the connection
	}

	// the drop is counted on the fcc listener
	body := scrapeMetricsHTTP(t, addrs["control"])
	if !strings.Contains(body, `forecourt_sim_write_timeouts_total{listener="fcc"}`) {
		t.Fatalf("the fcc write-timeout counter is missing from the scrape:\n%s", body)
	}
}
