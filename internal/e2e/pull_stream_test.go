// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
)

// drainPull reads one docker pull stream end to end and reports the
// first error event: the Docker API answers a failed pull with HTTP
// 200 and reports the failure inside the JSON event stream after
// the headers are sent, so a plain drain would log a broken pull as
// a present image.
func drainPull(image string, r io.Reader) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		// Moby omits both error fields on clean frames, so their
		// PRESENCE is the failure signal: errorDetail is the
		// canonical descriptor (code and message), the error
		// string is its deprecated convenience twin, and either
		// can arrive without a usable message (code only, empty
		// message, empty object, empty string).
		var ev struct {
			Error       *string `json:"error"`
			ErrorDetail *struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.ErrorDetail == nil && ev.Error == nil {
			continue
		}
		msg := ""
		if ev.ErrorDetail != nil {
			msg = ev.ErrorDetail.Message
		}
		if msg == "" && ev.Error != nil {
			msg = *ev.Error
		}
		if msg == "" {
			msg = "error event without a message"
		}
		return fmt.Errorf("%s: registry error: %s", image, msg)
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s: pull stream: %w", image, err)
	}
	return nil
}

// TestDrainPullFailsOnErrorEvent: an error object inside an HTTP 200
// pull stream is a failed pull; the drain must surface it, not
// discard it (the pre-fix code drained with io.Copy(io.Discard) and
// logged the image as present - the exact confusion the
// odoo-integration CI red showed).
func TestDrainPullFailsOnErrorEvent(t *testing.T) {
	stream := strings.NewReader(
		`{"status":"Pulling from library/odoo"}` + "\n" +
			`{"errorDetail":{"message":"failed to extract layer"},"error":"failed to extract layer"}` + "\n")
	if err := drainPull("odoo:20", stream); err == nil {
		t.Fatal("the drain must fail on an error event inside the pull stream")
	}
}

// TestDrainPullFailsOnErrorDetailOnly: Moby's canonical error event
// carries errorDetail (code and message); the error string field is
// its deprecated convenience twin. A stream whose failure arrives
// as errorDetail alone must fail the drain too - the closing gate
// caught that the first fix keyed only on the deprecated field.
func TestDrainPullFailsOnErrorDetailOnly(t *testing.T) {
	stream := strings.NewReader(
		`{"status":"Pulling from library/odoo"}` + "\n" +
			`{"errorDetail":{"code":"UNKNOWN","message":"registry returned an error"}}` + "\n")
	if err := drainPull("odoo:20", stream); err == nil {
		t.Fatal("the drain must fail on an errorDetail event without the error twin")
	}
}

// TestDrainPullFailsOnBareErrorDescriptors: Moby omits both error
// fields on clean frames (omitempty), so the PRESENCE of either is
// the failure signal - even when the message is empty. The closing
// gate caught that keying on the message drained code-only and
// empty descriptors as success.
func TestDrainPullFailsOnBareErrorDescriptors(t *testing.T) {
	cases := []string{
		`{"errorDetail":{"code":1}}`,
		`{"errorDetail":{"code":401,"message":""}}`,
		`{"errorDetail":{}}`,
		`{"error":""}`,
	}
	for _, line := range cases {
		stream := strings.NewReader(`{"status":"Pulling from library/odoo"}` + "\n" + line + "\n")
		if err := drainPull("odoo:20", stream); err == nil {
			t.Fatalf("the drain must fail on a bare error descriptor: %s", line)
		}
	}
}

// TestDrainPullPassesCleanStream: progress events alone mean the
// pull worked; the drain returns nil.
func TestDrainPullPassesCleanStream(t *testing.T) {
	stream := strings.NewReader(
		`{"status":"Pulling from library/odoo"}` + "\n" +
			`{"status":"Download complete"}` + "\n" +
			`{"status":"Status: Image is up to date for odoo:20"}` + "\n")
	if err := drainPull("odoo:20", stream); err != nil {
		t.Fatalf("a clean stream must drain without error, got: %v", err)
	}
}
