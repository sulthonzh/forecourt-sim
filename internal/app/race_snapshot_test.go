// SPDX-License-Identifier: Apache-2.0
package app

import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestSnapshotAndRestoreRaceNothing exercises, under the race
// detector, the two access pairs that had no common lock: the
// snapshot's scenario field reads against the scenario driver's
// writes (a clock advance fires the steps in another goroutine),
// and the restore's post-reconcile faults reads against SetFault's
// writes. The assertions are plain sanity checks; the race detector
// is the real judge, and it fails the test on any unsynchronised
// pair.
func TestSnapshotAndRestoreRaceNothing(t *testing.T) {
	st, err := Load("", Options{
		ClockMode: "manual", Seed: 2027, Scenario: "golden",
		Listen: Listen{
			FCC: "127.0.0.1:0", Dispenser: "127.0.0.1:0", Payment: "127.0.0.1:0",
			Printer: "127.0.0.1:0", Control: "127.0.0.1:0",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = st.Serve(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(st.Addresses()) < 5 {
		if time.Now().After(deadline) {
			t.Fatal("listeners did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// part A: the snapshot's scenario reads vs the driver's writes
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				st.controlPost("/clock", []byte(`{"advance_ms":5}`))
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				st.SnapshotState()
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)
	close(stop)
	wg.Wait()

	// part B: the restore's faults reads vs SetFault's writes
	state := st.SnapshotState()
	stop = make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				st.restoreState(state)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = st.SetFault("fcc_mute", true)
				_ = st.SetFault("fcc_mute", false)
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)
	close(stop)
	wg.Wait()

	if len(st.SnapshotState()) == 0 {
		t.Fatal("the snapshot must stay non-empty")
	}
}
