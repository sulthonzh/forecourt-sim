// SPDX-License-Identifier: Apache-2.0
// The printer bounds end to end (SEC-2): a newline-free printable
// stream past the line cap drops the feeding connection and counts
// oversized_dropped_total{surface="printer"}.
package e2e_test

import (
	"bytes"
	"net"
	"regexp"
	"testing"
	"time"
)

// TestPrinterLineCapDropsTheConnection: the 4096 byte line cap drops
// the feeding connection mid-line (no line feed ever arrives) and
// the anomaly counts in the oversized family.
func TestPrinterLineCapDropsTheConnection(t *testing.T) {
	st, stop := boot(t)
	defer stop()
	addrs := st.Addresses()

	conn, err := net.Dial("tcp", addrs["printer"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	big := bytes.Repeat([]byte("A"), 5000) // no line feed: past the cap
	if _, err := conn.Write(big); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	for {
		if _, err := conn.Read(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatalf("the newline-free over-length stream must drop the connection: no close within 5s")
			}
			break
		}
	}

	// bounded wait loop (the repo's counter-assertion pattern): poll
	// the scrape until the counter moves, never a bare sleep
	re := regexp.MustCompile(`forecourt_sim_oversized_dropped_total\{surface="printer"\} ([0-9]+)`)
	deadline := time.Now().Add(3 * time.Second)
	for {
		body := scrapeMetricsHTTP(t, addrs["control"])
		m := re.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no printer oversized counter line in the scrape:\n%s", body)
		}
		if m[1] != "0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the printer oversized counter did not move: %s", m[0])
		}
		time.Sleep(20 * time.Millisecond)
	}
}
