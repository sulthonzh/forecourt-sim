// SPDX-License-Identifier: Apache-2.0
package app

import (
	"net"
	"testing"
	"time"
)

// TestPrinterReceiptCeilingCounts: cuts past the per-run ceiling mint
// no files and move forecourt_sim_printer_dropped_receipts_total
// (SEC-2), the full chain over the wire.
func TestPrinterReceiptCeilingCounts(t *testing.T) {
	st, stop := bootShed(t)
	defer stop()
	conn, err := net.Dial("tcp", st.Addresses()["printer"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	cut := []byte{0x1D, 'V', 0}
	b := make([]byte, 0, len(cut)*10001)
	for i := 0; i < 10001; i++ {
		b = append(b, cut...)
	}
	if _, err := conn.Write(b); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for st.m.printerDroppedReceipts.With().Value() < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("the dropped-receipts counter must move, got %d", st.m.printerDroppedReceipts.With().Value())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
