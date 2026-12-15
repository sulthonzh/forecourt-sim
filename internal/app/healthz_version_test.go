// SPDX-License-Identifier: Apache-2.0
package app_test

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/app"
)

// TestHealthzCarriesTheProductVersion: GET /healthz answers
// {"ok":true,"version":<stamped value>}; the ok key keeps its
// meaning and an unstamped build reports dev. The field is
// additive: the wire v stays 1 and no existing key moves.
func TestHealthzCarriesTheProductVersion(t *testing.T) {
	st, stop := bootManual(t, app.Options{})
	defer stop()
	rec := httptest.NewRecorder()
	st.ControlRouter().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /healthz must answer 200, got %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("healthz body must be JSON: %v", err)
	}
	if body["ok"] != true {
		t.Fatalf("the ok key must stay true: %v", body)
	}
	if body["version"] != "dev" {
		t.Fatalf("an unstamped build must report version dev: %v", body)
	}
}
