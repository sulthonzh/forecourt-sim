// SPDX-License-Identifier: Apache-2.0
// The activity counters (OBS-1): the fsc and atg surfaces count wire
// lines and frames per direction in messages_total; the test asserts
// the counter VALUE, not just the family's TYPE line.
package e2e_test

import (
	"net"
	"regexp"
	"testing"
	"time"
)

// counterLine reads one labelled counter's value from the scrape.
func counterLine(t *testing.T, body, series string) string {
	t.Helper()
	re := regexp.MustCompile(regexp.QuoteMeta(series) + ` ([0-9]+)`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no %s line in the scrape:\n%s", series, body)
	}
	return m[1]
}

// TestMessagesCountedOnFSCAndATG: one command line exchange moves
// the fsc counters, one gauge frame moves the atg counters; the
// greeting banner is not a message.
func TestMessagesCountedOnFSCAndATG(t *testing.T) {
	st, stop := bootFSC(t)
	defer stop()
	addrs := st.Addresses()

	fconn, err := net.Dial("tcp", addrs["fsc"])
	if err != nil {
		t.Fatal(err)
	}
	defer fconn.Close()
	_ = fconn.SetDeadline(time.Now().Add(5 * time.Second))
	fscRead(t, fconn, "Password: ")
	fscSend(t, fconn, "hello", "l>")

	ac, err := net.Dial("tcp", addrs["atg"])
	if err != nil {
		t.Fatal(err)
	}
	defer ac.Close()
	_ = ac.SetDeadline(time.Now().Add(5 * time.Second))
	atgExchange(t, ac, "\x01i20100\x03")

	// bounded wait loop (the repo's counter-assertion pattern): poll
	// the scrape until every series moves, never a bare sleep
	deadline := time.Now().Add(3 * time.Second)
	for {
		body := scrapeMetricsHTTP(t, addrs["control"])
		inF := counterLine(t, body, `forecourt_sim_messages_total{dir="in",surface="fsc"}`)
		outF := counterLine(t, body, `forecourt_sim_messages_total{dir="out",surface="fsc"}`)
		inA := counterLine(t, body, `forecourt_sim_messages_total{dir="in",surface="atg"}`)
		outA := counterLine(t, body, `forecourt_sim_messages_total{dir="out",surface="atg"}`)
		if inF != "0" && outF != "0" && inA != "0" && outA != "0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the messages_total counters did not move:\n%s", body)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
