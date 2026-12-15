// SPDX-License-Identifier: Apache-2.0
package contract_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/contract"
	"github.com/sulthonzh/forecourt-sim/internal/jsonschema"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// contractSet loads every schema under contracts/v1.
func contractSet(t *testing.T) *jsonschema.Set {
	t.Helper()
	dir := filepath.Join(repoRoot(t), "contracts", "v1")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	set := jsonschema.NewSet()
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := set.Add(e.Name(), raw); err != nil {
			t.Fatalf("load %s: %v", e.Name(), err)
		}
	}
	return set
}

func readExample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "contracts", "v1", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// roundTrip marshals the decoded struct, decodes the bytes again and
// marshals once more; the two byte sequences must be equal. (The
// structs carry json.RawMessage fields, which compact on marshal, so
// struct equality is not the right check; bytes are.)
func roundTrip(t *testing.T, doc any) []byte {
	t.Helper()
	b1, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	fresh := doc
	if err := json.Unmarshal(b1, &fresh); err != nil {
		t.Fatalf("re-decode: %v", err)
	}
	b2, err := json.Marshal(fresh)
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if string(b1) != string(b2) {
		t.Fatalf("round trip is not byte stable:\n%s\n%s", b1, b2)
	}
	return b1
}

// typedDecode decodes a data payload into the Go struct that mirrors
// the named $defs entry.
func typedDecode(defName string, raw json.RawMessage) (any, error) {
	var target any
	switch defName {
	case "authoriseData":
		target = &contract.AuthoriseData{}
	case "presetData":
		target = &contract.PresetData{}
	case "fpRef":
		target = &contract.FpRef{}
	case "priceData":
		target = &contract.PriceData{}
	case "totalsQuery":
		target = &contract.TotalsQuery{}
	case "nozzleRef":
		target = &contract.NozzleRef{}
	case "dispenserRef":
		target = &contract.DispenserRef{}
	case "dispenserStatus":
		target = &contract.DispenserStatus{}
	case "totalsResult":
		target = &contract.TotalsResult{}
	case "priceResult":
		target = &contract.PriceResult{}
	case "saleAccepted":
		target = &contract.SaleAccepted{}
	case "qrPresentResult":
		target = &contract.QRPresentResult{}
	case "statusResult":
		target = &contract.StatusResult{}
	case "responseData":
		target = &contract.ResponseData{}
	case "fpStatus":
		target = &contract.FpStatus{}
	case "transactionData":
		target = &contract.Transaction{}
	case "priceChangedData":
		target = &contract.PriceChangedData{}
	case "deviceStatusData":
		target = &contract.DeviceStatusData{}
	case "alarmData":
		target = &contract.AlarmData{}
	case "saleData":
		target = &contract.SaleData{}
	case "referenceQuery":
		target = &contract.ReferenceQuery{}
	case "qrPresentData":
		target = &contract.QRPresentData{}
	case "paymentResultData":
		target = &contract.PaymentResultData{}
	case "reversalResultData":
		target = &contract.ReversalResultData{}
	case "qrisStatusData":
		target = &contract.QRISStatusData{}
	case "clockState":
		target = &contract.ClockState{}
	case "clockInput":
		target = &contract.ClockInput{}
	case "fault":
		target = &contract.Fault{}
	case "action":
		target = &contract.Action{}
	case "scenario":
		target = &contract.Scenario{}
	case "scenarioStep":
		target = &contract.ScenarioStep{}
	case "snapshot":
		target = &contract.Snapshot{}
	case "resetInput":
		target = &contract.ResetInput{}
	case "oracleTank":
		target = &contract.OracleTank{}
	case "oracleReport":
		target = &contract.OracleReport{}
	case "transcriptRecord":
		target = &contract.TranscriptRecord{}
	default:
		target = &map[string]any{}
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return nil, err
	}
	return target, nil
}

// dataOf returns the decoded data payload of an element (nil for an
// absent data field, which the envelope schema allows).
func dataOf(el map[string]any) any {
	switch d := el["data"].(type) {
	case json.RawMessage:
		var v any
		if err := json.Unmarshal(d, &v); err != nil {
			return map[string]any{}
		}
		return v
	case map[string]any:
		return d
	default:
		return map[string]any{}
	}
}

func bytesOf(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

func TestMessageExamples(t *testing.T) {
	set := contractSet(t)
	dir := filepath.Join(repoRoot(t), "contracts", "v1", "examples")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, "-messages.json") && !strings.HasSuffix(name, "-receipt.json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		// printer receipt records validate against printer.json#/$defs/receipt
		if strings.HasSuffix(name, "-receipt.json") {
			var receipts []map[string]any
			if err := json.Unmarshal(raw, &receipts); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for i, rc := range receipts {
				if errs := set.ValidateAt("printer.json#/$defs/receipt", rc); len(errs) != 0 {
					t.Fatalf("%s[%d]: %s", name, i, strings.Join(errs, "; "))
				}
				var doc contract.Receipt
				b, err := json.Marshal(rc)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(b, &doc); err != nil {
					t.Fatalf("%s[%d]: typed decode: %v", name, i, err)
				}
				b1, _ := json.Marshal(doc)
				var doc2 contract.Receipt
				if err := json.Unmarshal(b1, &doc2); err != nil {
					t.Fatal(err)
				}
				b2, _ := json.Marshal(doc2)
				if string(b1) != string(b2) {
					t.Fatalf("%s[%d]: receipt round trip not byte stable", name, i)
				}
				checked++
			}
			continue
		}
		var elements []map[string]any
		if err := json.Unmarshal(raw, &elements); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		// correlate response ids with their request types
		requestType := map[string]string{}
		for _, el := range elements {
			if tp, _ := el["type"].(string); strings.HasPrefix(tp, "request.") {
				id, _ := el["id"].(string)
				requestType[id] = tp
			}
		}
		// wave 2a: the surface schema this file speaks (its
		// per-surface envelope and its requestTypes members),
		// plus the responses that answer the documented
		// negative exchanges (ok false with unknown_type or
		// unsupported_version: the step-9 error journeys)
		schemaFile, envDef, reqTypes := surfaceOf(t, name)
		negativeAnswer := map[string]string{}
		for _, el := range elements {
			if tp, _ := el["type"].(string); tp == "response" {
				data, _ := el["data"].(map[string]any)
				if okFlag, _ := data["ok"].(bool); !okFlag {
					errObj, _ := data["error"].(map[string]any)
					code, _ := errObj["code"].(string)
					if code == "unknown_type" || code == "unsupported_version" {
						id, _ := el["id"].(string)
						if id != "" {
							negativeAnswer[id] = code
						}
					}
				}
			}
		}
		for i, el := range elements {
			where := fmt.Sprintf("%s[%d]", e.Name(), i)
			tp, _ := el["type"].(string)
			// 1: the whole element validates as its surface's
			// envelope. One documented exception, the wave-2a
			// negative exchanges: an off-vocabulary request is
			// allowed exactly when the response with the same
			// id answers it - a well formed request envelope
			// whose type another surface owns with unknown_type,
			// a request carrying v != 1 with unsupported_version.
			// The version field is the exchange's subject, so a
			// v != 1 record is still validated field by field
			// against requestEnvelope with v coerced to 1: a
			// malformed negative exchange fails here instead
			// of sailing through the exception.
			negCode := ""
			if strings.HasPrefix(tp, "request.") {
				if vv, _ := el["v"].(float64); vv != 1 {
					negCode = "unsupported_version"
					probe := map[string]any{}
					for k, val := range el {
						probe[k] = val
					}
					probe["v"] = float64(1)
					if errs := set.ValidateAt("common.json#/$defs/requestEnvelope", probe); len(errs) != 0 {
						t.Fatalf("%s (%s): unsupported-version exchange request is otherwise malformed: %s", where, tp, strings.Join(errs, "; "))
					}
				} else if !reqTypes[tp] {
					if len(set.ValidateAt("common.json#/$defs/requestEnvelope", el)) == 0 {
						negCode = "unknown_type"
					}
				}
			}
			if negCode != "" {
				id, _ := el["id"].(string)
				if id == "" || negativeAnswer[id] != negCode {
					t.Fatalf("%s (%s): off-vocabulary request must be answered by the %s response with the same id", where, tp, negCode)
				}
			} else if errs := set.ValidateAt(schemaFile+"#/$defs/"+envDef, el); len(errs) != 0 {
				t.Fatalf("%s (%s): envelope: %s", where, tp, strings.Join(errs, "; "))
			} else if strings.HasPrefix(tp, "request.") {
				// the surface envelope leaves id and seq optional for
				// every type, so a request carrying seq or an event
				// carrying id would clear the check above: every
				// record must also clear its kind envelope (wave-2a
				// review residual)
				if errs := set.ValidateAt("common.json#/$defs/requestEnvelope", el); len(errs) != 0 {
					t.Fatalf("%s (%s): request envelope: %s", where, tp, strings.Join(errs, "; "))
				}
			} else if strings.HasPrefix(tp, "event.") {
				if errs := set.ValidateAt("common.json#/$defs/eventEnvelope", el); len(errs) != 0 {
					t.Fatalf("%s (%s): event envelope: %s", where, tp, strings.Join(errs, "; "))
				}
			}
			// 2: data validates against the dispatched def
			def, ok := contract.Dispatch[tp]
			if !ok {
				t.Fatalf("%s: dispatch table has no entry for %q", where, tp)
			}
			if def != "" {
				if errs := set.ValidateAt(def, dataOf(el)); len(errs) != 0 {
					t.Fatalf("%s (%s): data: %s", where, tp, strings.Join(errs, "; "))
				}
				// 3: the typed decode must not error
				defName := def[strings.LastIndex(def, "/")+1:]
				if _, err := typedDecode(defName, bytesOf(dataOf(el))); err != nil {
					t.Fatalf("%s (%s): typed decode: %v", where, tp, err)
				}
			}
			// 4: a response result validates against the result table
			if tp == "response" {
				data, _ := dataOf(el).(map[string]any)
				if ok, _ := data["ok"].(bool); ok {
					id, _ := el["id"].(string)
					reqType := requestType[id]
					resDef, ok := contract.ResultTable[reqType]
					if !ok {
						t.Fatalf("%s: result table has no entry for %q", where, reqType)
					}
					if errs := set.ValidateAt(resDef, data["result"]); len(errs) != 0 {
						t.Fatalf("%s: result of %s: %s", where, reqType, strings.Join(errs, "; "))
					}
				}
			}
			// 5: envelope round trip is byte stable (decode, marshal,
			// decode, marshal; compare the byte sequences)
			var env contract.Envelope
			b, err := json.Marshal(el)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &env); err != nil {
				t.Fatalf("%s: envelope typed decode: %v", where, err)
			}
			b1, _ := json.Marshal(env)
			var env2 contract.Envelope
			if err := json.Unmarshal(b1, &env2); err != nil {
				t.Fatal(err)
			}
			b2, _ := json.Marshal(env2)
			if string(b1) != string(b2) {
				t.Fatalf("%s: envelope round trip not byte stable:\n%s\n%s", where, b1, b2)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no message example files were checked")
	}
}

func TestControllerSpotChecks(t *testing.T) {
	raw := readExample(t, "controller-messages.json")
	var elements []struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &elements); err != nil {
		t.Fatal(err)
	}
	var txn *contract.Transaction
	for _, el := range elements {
		if el.Type == "event.transaction" {
			txn = &contract.Transaction{}
			if err := json.Unmarshal(el.Data, txn); err != nil {
				t.Fatal(err)
			}
		}
	}
	if txn == nil {
		t.Fatal("example has no event.transaction")
	}
	if txn.VolumeML != 10000 || txn.AmountMinor != 100000 {
		t.Fatalf("want volume 10000 amount 100000, got %d/%d", txn.VolumeML, txn.AmountMinor)
	}
	if txn.TCVolumeML != 10000 || txn.TagLength != 0 {
		t.Fatalf("want tc_volume 10000 tag_length 0, got %d/%d", txn.TCVolumeML, txn.TagLength)
	}
	roundTrip(t, txn)
}

func TestPaymentSpotChecks(t *testing.T) {
	raw := readExample(t, "payment-messages.json")
	var elements []struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &elements); err != nil {
		t.Fatal(err)
	}
	var sale *contract.SaleData
	for _, el := range elements {
		if el.Type == "request.sale" && sale == nil {
			sale = &contract.SaleData{}
			if err := json.Unmarshal(el.Data, sale); err != nil {
				t.Fatal(err)
			}
		}
	}
	if sale == nil {
		t.Fatal("example has no request.sale")
	}
	if sale.Method != "card" || sale.AmountMinor != 100000 {
		t.Fatalf("want method card amount 100000, got %s/%d", sale.Method, sale.AmountMinor)
	}
	roundTrip(t, sale)
}

// TestPaymentExampleIsSimulatable: the example dialogue must only use
// transitions the terminal can produce. A reversal is only legal for
// a reference whose outcome timed out to unknown, and a QRIS dialog
// walks presented, scanned, pending, settled in order (expired and
// failed may cut the walk short).
func TestPaymentExampleIsSimulatable(t *testing.T) {
	raw := readExample(t, "payment-messages.json")
	var elements []struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &elements); err != nil {
		t.Fatal(err)
	}
	outcome := map[string]string{} // card sale reference -> last outcome
	qrState := map[string]string{} // QRIS reference -> last state
	qrNext := map[string]string{   // the QRIS ladder
		"presented": "scanned",
		"scanned":   "pending",
		"pending":   "settled",
	}
	sold := map[string]bool{}
	presented := map[string]bool{}
	for i, el := range elements {
		switch el.Type {
		case "request.sale":
			var d contract.SaleData
			if err := json.Unmarshal(el.Data, &d); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			sold[d.Reference] = true
			outcome[d.Reference] = "awaiting"
		case "request.qr_present":
			var d contract.QRPresentData
			if err := json.Unmarshal(el.Data, &d); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			presented[d.Reference] = true
			qrState[d.Reference] = ""
		case "event.payment_result":
			var d contract.PaymentResultData
			if err := json.Unmarshal(el.Data, &d); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			if !sold[d.Reference] {
				t.Fatalf("%d: payment_result for a sale the example never opened (%s)", i, d.Reference)
			}
			outcome[d.Reference] = d.Outcome
		case "event.qris_status":
			var d contract.QRISStatusData
			if err := json.Unmarshal(el.Data, &d); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			if !presented[d.Reference] {
				t.Fatalf("%d: qris_status for a dialog the example never presented (%s)", i, d.Reference)
			}
			if qrState[d.Reference] == "" {
				if d.State != "presented" {
					t.Fatalf("%d: qris %s: the first state must be presented, got %q", i, d.Reference, d.State)
				}
			} else if want := qrNext[qrState[d.Reference]]; d.State != want && d.State != "expired" && d.State != "failed" {
				t.Fatalf("%d: qris %s: state %q cannot follow %q (want %s)", i, d.Reference, d.State, qrState[d.Reference], want)
			}
			qrState[d.Reference] = d.State
		case "request.reversal":
			var d contract.ReferenceQuery
			if err := json.Unmarshal(el.Data, &d); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			if outcome[d.Reference] != "timeout_unknown" {
				t.Fatalf("%d: reversal of %s with outcome %q: the terminal only reverses an unknown outcome", i, d.Reference, outcome[d.Reference])
			}
			outcome[d.Reference] = "reversed"
		case "request.status":
			var d contract.ReferenceQuery
			if err := json.Unmarshal(el.Data, &d); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			if !sold[d.Reference] && !presented[d.Reference] {
				t.Fatalf("%d: status for a reference the example never opened (%s)", i, d.Reference)
			}
		}
	}
}

// controlBodies pairs each element index of control-bodies.json with
// the $defs entry its field shape names.
var controlBodies = []string{"clockState", "clockInput", "action", "fault", "snapshot", "resetInput", "oracleReport"}

func TestControlBodiesExample(t *testing.T) {
	set := contractSet(t)
	raw := readExample(t, "control-bodies.json")
	var elements []map[string]any
	if err := json.Unmarshal(raw, &elements); err != nil {
		t.Fatal(err)
	}
	if len(elements) != len(controlBodies) {
		t.Fatalf("want %d control bodies, got %d", len(controlBodies), len(elements))
	}
	for i, el := range elements {
		def := "control.json#/$defs/" + controlBodies[i]
		if errs := set.ValidateAt(def, el); len(errs) != 0 {
			t.Fatalf("control-bodies.json[%d] (%s): %s", i, controlBodies[i], strings.Join(errs, "; "))
		}
		defName := controlBodies[i]
		if _, err := typedDecode(defName, bytesOf(el)); err != nil {
			t.Fatalf("control-bodies.json[%d]: typed decode: %v", i, err)
		}
	}
	// spot check: the oracle tank of the pack's worked example
	var report contract.OracleReport
	b, err := json.Marshal(elements[6])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatal(err)
	}
	tk := report.Tanks[0]
	if tk.ExpectedML != 29990000 || tk.VarianceML != 0 {
		t.Fatalf("want expected 29990000 variance 0, got %d/%d", tk.ExpectedML, tk.VarianceML)
	}
	roundTrip(t, &report)
}

func TestRecorderTranscriptExample(t *testing.T) {
	set := contractSet(t)
	raw := readExample(t, "recorder-transcript.json")
	var elements []map[string]any
	if err := json.Unmarshal(raw, &elements); err != nil {
		t.Fatal(err)
	}
	if len(elements) < 4 {
		t.Fatalf("want at least 4 transcript records, got %d", len(elements))
	}
	for i, el := range elements {
		if errs := set.ValidateAt("recorder.json#/$defs/transcriptRecord", el); len(errs) != 0 {
			t.Fatalf("recorder-transcript.json[%d]: %s", i, strings.Join(errs, "; "))
		}
		if _, err := typedDecode("transcriptRecord", bytesOf(el)); err != nil {
			t.Fatalf("recorder-transcript.json[%d]: typed decode: %v", i, err)
		}
	}
	var header contract.TranscriptRecord
	b, err := json.Marshal(elements[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &header); err != nil {
		t.Fatal(err)
	}
	if header.Kind != "header" || header.Seed == nil || *header.Seed != 2027 || header.Config == nil {
		t.Fatalf("header: kind %s seed %v config nil %t", header.Kind, header.Seed, header.Config == nil)
	}
	if header.Config.StationID != "stn-01" {
		t.Fatalf("header config station: %s", header.Config.StationID)
	}
	roundTrip(t, &header)
}

// TestAuthoriseDataMatchesTheLaxServer pins the schema to the
// server's optionality: only fuelling_point is required, user_id and
// preset are optional (the server defaults a missing preset to none).
func TestAuthoriseDataMatchesTheLaxServer(t *testing.T) {
	set := contractSet(t)
	cases := []struct {
		name    string
		payload json.RawMessage
	}{
		{"fuelling point only", json.RawMessage(`{"fuelling_point":"FP1"}`)},
		{"with user and preset", json.RawMessage(`{"fuelling_point":"FP1","user_id":"u1","preset":{"kind":"volume","volume_ml":1000}}`)},
	}
	for _, tc := range cases {
		var payload any
		if err := json.Unmarshal(tc.payload, &payload); err != nil {
			t.Fatal(err)
		}
		if errs := set.ValidateAt("controller.json#/$defs/authoriseData", payload); len(errs) != 0 {
			t.Fatalf("%s does not validate: %s", tc.name, strings.Join(errs, "; "))
		}
	}
}

func TestStationExample(t *testing.T) {
	set := contractSet(t)
	raw := readExample(t, "station.json")
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	errs := set.ValidateAt("station.json#/$defs/station", decoded)
	if len(errs) != 0 {
		t.Fatalf("station example does not validate: %s", strings.Join(errs, "; "))
	}
	var doc contract.StationDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("typed decode: %v", err)
	}
	if len(doc.FuellingPoints) != 4 {
		t.Fatalf("want 4 fuelling points, got %d", len(doc.FuellingPoints))
	}
	if len(doc.Tanks) != 3 {
		t.Fatalf("want 3 tanks, got %d", len(doc.Tanks))
	}
	if doc.Products[0].UnitPriceMinor != 10000 {
		t.Fatalf("want GAS95 price 10000, got %d", doc.Products[0].UnitPriceMinor)
	}
	roundTrip(t, &doc)
}

// TestSurfaceVocabularyEnvelopes pins the wave-2a vocabulary freeze:
// the per-kind envelopes and the per-surface type enums. The positive
// checks come first on purpose: against today's schema set the new
// defs do not exist, ValidateAt answers with the missing-def error,
// and a negative-only test would pass vacuously; the positives are
// what fail RED. Numbers are float64 on purpose: the validator's
// integer type check accepts only float64 and json.Number
// (internal/jsonschema toFloat), so a Go int literal would fail every
// integer check and make the negatives pass vacuously.
func TestSurfaceVocabularyEnvelopes(t *testing.T) {
	set := contractSet(t)

	// 1. a clean request satisfies requestEnvelope
	req := map[string]any{
		"v": float64(1), "type": "request.get_station", "id": "vx",
		"ts": "2027-01-01T00:00:01.000Z", "data": map[string]any{},
	}
	if errs := set.ValidateAt("common.json#/$defs/requestEnvelope", req); len(errs) != 0 {
		t.Fatalf("requestEnvelope must accept a clean request: %s", strings.Join(errs, "; "))
	}

	// 2. a request carrying seq is not a request: the loose envelope
	//    accepts it today, and that acceptance is the defect
	reqSeq := map[string]any{
		"v": float64(1), "type": "request.get_station", "id": "vx", "seq": float64(1),
		"ts": "2027-01-01T00:00:01.000Z", "data": map[string]any{},
	}
	if errs := set.ValidateAt("common.json#/$defs/requestEnvelope", reqSeq); !strings.Contains(strings.Join(errs, "; "), "additional property") {
		t.Fatalf("requestEnvelope must reject a request carrying seq, got %v", errs)
	}

	// 3. the controller requestTypes enum holds its own types, not a
	//    dispenser's (checks 3 and 5 hand ValidateAt a bare string
	//    instance; the validator checks enums on any value shape)
	if errs := set.ValidateAt("controller.json#/$defs/requestTypes", "request.get_fp"); len(errs) != 0 {
		t.Fatalf("controller requestTypes must contain request.get_fp: %s", strings.Join(errs, "; "))
	}
	if errs := set.ValidateAt("controller.json#/$defs/requestTypes", "request.get_price"); !strings.Contains(strings.Join(errs, "; "), "not in enum") {
		t.Fatalf("controller requestTypes must reject request.get_price, got %v", errs)
	}

	// 4. the controller envelope rejects a dispenser-surface request
	//    too (the per-surface union enum, object instance)
	dispReq := map[string]any{
		"v": float64(1), "type": "request.get_price", "id": "vx",
		"ts": "2027-01-01T00:00:01.000Z", "data": map[string]any{},
	}
	if errs := set.ValidateAt("controller.json#/$defs/controllerEnvelope", dispReq); !strings.Contains(strings.Join(errs, "; "), "not in enum") {
		t.Fatalf("controllerEnvelope must reject request.get_price, got %v", errs)
	}

	// 5. request.get_price belongs to the dispenser enum
	if errs := set.ValidateAt("dispenser.json#/$defs/requestTypes", "request.get_price"); len(errs) != 0 {
		t.Fatalf("dispenser requestTypes must contain request.get_price: %s", strings.Join(errs, "; "))
	}

	// 6. a response satisfies responseEnvelope: const response type,
	//    id and seq both allowed
	resp := map[string]any{
		"v": float64(1), "type": "response", "id": "vx", "seq": float64(2),
		"ts":   "2027-01-01T00:00:02.000Z",
		"data": map[string]any{"ok": true, "result": map[string]any{"accepted": true}},
	}
	if errs := set.ValidateAt("common.json#/$defs/responseEnvelope", resp); len(errs) != 0 {
		t.Fatalf("responseEnvelope must accept a response: %s", strings.Join(errs, "; "))
	}

	// 7. an event satisfies eventEnvelope and never carries id: the
	//    id/seq split is part of the freeze
	ev := map[string]any{
		"v": float64(1), "type": "event.fp_state", "seq": float64(3),
		"ts": "2027-01-01T00:00:03.000Z", "data": map[string]any{},
	}
	if errs := set.ValidateAt("common.json#/$defs/eventEnvelope", ev); len(errs) != 0 {
		t.Fatalf("eventEnvelope must accept a clean event: %s", strings.Join(errs, "; "))
	}
	evID := map[string]any{
		"v": float64(1), "type": "event.fp_state", "id": "vx", "seq": float64(3),
		"ts": "2027-01-01T00:00:03.000Z", "data": map[string]any{},
	}
	if errs := set.ValidateAt("common.json#/$defs/eventEnvelope", evID); !strings.Contains(strings.Join(errs, "; "), "additional property") {
		t.Fatalf("eventEnvelope must reject an event carrying id, got %v", errs)
	}
}
