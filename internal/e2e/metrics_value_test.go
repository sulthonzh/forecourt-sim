// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"io"
	"net"
	"net/http"
	"regexp"
	"testing"
	"time"
)

// TestOversizedFrameIsCounted drives one over-length frame into
// the dispenser listener and asserts the counter VALUE, not just
// the family's TYPE line (audit round 3, finding 2: the metrics
// test asserted shapes only, so the counter could stay dead).
func TestOversizedFrameIsCounted(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	addrs := st.Addresses()

	conn, err := net.Dial("tcp", addrs["dispenser"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	big := make([]byte, 1<<20+64) // past the 1 MiB frame cap
	for i := range big {
		big[i] = 'a'
	}
	big[len(big)-1] = '\n'
	// the write may fail once the server drops the connection: the
	// frame has been delivered either way
	_, _ = conn.Write(big)
	time.Sleep(300 * time.Millisecond)

	body := scrapeMetricsHTTP(t, addrs["control"])
	re := regexp.MustCompile(`forecourt_sim_oversized_dropped_total\{surface="dispenser"\} ([0-9]+)`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no oversized counter line in the scrape:\n%s", body)
	}
	if m[1] == "0" {
		t.Fatalf("the oversized counter did not move: %s", m[0])
	}
}

// scrapeMetricsHTTP reads /metrics over the real control listener.
func scrapeMetricsHTTP(t *testing.T, controlAddr string) string {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + controlAddr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
