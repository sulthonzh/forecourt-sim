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
		var ev struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Error != "" {
			return fmt.Errorf("%s: registry error: %s", image, ev.Error)
		}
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
