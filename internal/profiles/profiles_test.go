// SPDX-License-Identifier: Apache-2.0
package profiles_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/profiles"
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

// expectedSet is the exact 51 name set of section 4 of the plan plus
// the three N-batch profiles (opw-petrovend-fsc3000, veeder-root-tls3xx,
// veeder-root-tls-hld).
var expectedSet = []string{
	"beijing-sanki", "bennett", "blue-sky", "castles", "cetil",
	"donghwa-prime", "dover-fusion", "escpos", "franklin-ts550",
	"gasboy-orpak-commverter", "gilbarco-doms-pss5000", "gilbarco-epsilon",
	"gilbarco-passport-dbox", "gilbarco-two-wire", "hongyang",
	"ingenico-axium", "invenco-icf-p2828", "invenco-infx", "itl-enabler",
	"korea-ene", "langfeng", "midco", "midtrans", "nicepay",
	"nuovo-pignone", "opw-integra", "opw-petrovend-fsc3000",
	"opw-sitesentinel-nano", "orpak-sitemat360",
	"pax", "petrotec-pcc4", "qris", "rohe-box69", "schlumberger",
	"station-controller", "tatsuno", "technotrade-pts1", "technotrade-pts2",
	"tokheim-dispenser", "tokheim-fuel-pos", "tominaga",
	"veeder-root-tls-hld", "veeder-root-tls2", "veeder-root-tls3xx",
	"veeder-root-tls450plus", "verifone", "wayne-dart", "wayne-us-cl",
	"xendit", "changlong", "zhengcheng",
}

func loadAll(t *testing.T) []profiles.Profile {
	t.Helper()
	all, err := profiles.LoadDir(filepath.Join(repoRoot(t), "profiles"))
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestExactFileSet(t *testing.T) {
	all := loadAll(t)
	if len(all) != len(expectedSet) {
		t.Fatalf("want %d profiles, got %d", len(expectedSet), len(all))
	}
	seen := map[string]bool{}
	for _, p := range all {
		seen[p.ID] = true
	}
	for _, want := range expectedSet {
		if !seen[want] {
			t.Errorf("missing profile %s", want)
		}
	}
	if len(seen) != len(expectedSet) {
		t.Fatal("the set of loaded ids differs from the expected set")
	}
}

func TestStrictLoadRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	bad := `{"id":"x","vendor":"v","device":"d","class":"printer","transport":[],"claims":[],"status":"data-only","bogus_field":1}`
	path := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := profiles.LoadFile(path); err == nil {
		t.Fatal("a strict decode must reject unknown fields")
	}
}

func TestCitationsComplete(t *testing.T) {
	for _, p := range loadAll(t) {
		for _, c := range p.Claims {
			if c.Source.Doc == "" || c.Source.Locator == "" {
				t.Errorf("%s: claim %q lacks a doc or locator", p.ID, c.Claim)
			}
			if c.Source.URL == "" {
				t.Errorf("%s: claim source has no url", p.ID)
			}
			if !validFaithfulness(c.Faithfulness) {
				t.Errorf("%s: invalid faithfulness %q", p.ID, c.Faithfulness)
			}
		}
		for _, tr := range p.Transport {
			if tr.Source.URL == "" || tr.Source.Doc == "" {
				t.Errorf("%s: transport %q has an incomplete source", p.ID, tr.Name)
			}
			if !validKind(tr.Kind) {
				t.Errorf("%s: invalid transport kind %q", p.ID, tr.Kind)
			}
		}
		if !validClass(p.Class) {
			t.Errorf("%s: invalid class %q", p.ID, p.Class)
		}
		if !validStatus(p.Status) {
			t.Errorf("%s: invalid status %q", p.ID, p.Status)
		}
	}
}

func TestDefaultsAndInventoryAreCoveredByClaims(t *testing.T) {
	for _, p := range loadAll(t) {
		text := claimText(p)
		for k, v := range p.Defaults {
			if !strings.Contains(text, k) && !strings.Contains(text, valueString(v)) {
				t.Errorf("%s: default %s=%v is covered by no claim text", p.ID, k, v)
			}
		}
		for k, v := range p.Inventory {
			if !strings.Contains(text, k) && !strings.Contains(text, valueString(v)) {
				t.Errorf("%s: inventory %s=%d is covered by no claim text", p.ID, k, v)
			}
		}
	}
}

func TestBlockedProfilesSayWhatUnblocksThem(t *testing.T) {
	for _, p := range loadAll(t) {
		if p.Status != "blocked" {
			continue
		}
		if p.BlockedReason == "" || p.UnblockedBy == "" {
			t.Errorf("%s: blocked without blocked_reason or unblocked_by", p.ID)
		}
	}
}

// TestNoVendorVerifiedAndByteFaithfulOnlyWhenImplemented applies the
// gate finding: no vendor-verified faithfulness anywhere, and
// byte-faithful only where the profile status is implemented or
// partial.
func TestNoVendorVerifiedAndByteFaithfulOnlyWhenImplemented(t *testing.T) {
	for _, p := range loadAll(t) {
		for _, c := range p.Claims {
			if c.Faithfulness == "vendor-verified" {
				t.Errorf("%s: vendor-verified must not appear", p.ID)
			}
			if c.Faithfulness == "byte-faithful" && p.Status != "implemented" && p.Status != "partial" {
				t.Errorf("%s: byte-faithful claim in a %s profile", p.ID, p.Status)
			}
		}
	}
}

func TestMatrixCoversEveryProfileAndStatus(t *testing.T) {
	all := loadAll(t)
	matrix := profiles.Matrix(all)
	ids := map[string]bool{}
	statuses := map[string]bool{}
	for _, p := range all {
		ids[p.ID] = true
		statuses[p.Status] = true
	}
	for id := range ids {
		if !strings.Contains(matrix, "| "+id+" ") {
			t.Errorf("matrix has no row for %s", id)
		}
	}
	for status := range statuses {
		if !strings.Contains(matrix, status) {
			t.Errorf("matrix does not mention status %s", status)
		}
	}
}

// matrixRow returns the matrix table row for one profile id,
// pipe-split into trimmed fields.
func matrixRow(t *testing.T, matrix, id string) []string {
	t.Helper()
	for _, line := range strings.Split(matrix, "\n") {
		if strings.HasPrefix(line, "| "+id+" |") {
			fields := strings.Split(strings.Trim(line, "|"), "|")
			for i := range fields {
				fields[i] = strings.TrimSpace(fields[i])
			}
			return fields
		}
	}
	t.Fatalf("matrix has no row for %s", id)
	return nil
}

// TestMatrixCarriesTheDeviceColumnAndTransportSources: the generated
// table carries the device one-liner and the sources column
// aggregates the transport citations the claims do not name
// (issue #179).
func TestMatrixCarriesTheDeviceColumnAndTransportSources(t *testing.T) {
	all := loadAll(t)
	matrix := profiles.Matrix(all)
	if !strings.Contains(matrix, "| id | vendor | device | class | status | faithfulness | sources |") {
		t.Fatal("the matrix table must carry the device column")
	}
	for _, p := range all {
		row := matrixRow(t, matrix, p.ID)
		if len(row) != 7 || row[0] != p.ID || row[1] != p.Vendor || row[2] != p.Device {
			t.Fatalf("%s: the row must carry id, vendor and device: %v", p.ID, row)
		}
	}
	if row := matrixRow(t, matrix, "veeder-root-tls450plus"); !strings.Contains(row[6], "EDIM programming technical notification") {
		t.Fatalf("the tls450plus sources must aggregate the transport-only EDIM notification: %s", row[6])
	}
	if row := matrixRow(t, matrix, "dover-fusion"); !strings.Contains(row[6], "Wayne Fusion Forecourt System brochure WFS140006-B") {
		t.Fatalf("the dover-fusion sources must aggregate the transport-only brochure: %s", row[6])
	}
}

func claimText(p profiles.Profile) string {
	var sb strings.Builder
	for _, c := range p.Claims {
		sb.WriteString(c.Claim)
		sb.WriteString(" ")
	}
	return sb.String()
}

func valueString(v any) string {
	switch n := v.(type) {
	case string:
		return n
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func validClass(c string) bool {
	switch c {
	case "controller", "dispenser", "tank_gauge", "payment_terminal", "payment_gateway", "printer", "integrator":
		return true
	}
	return false
}

func validKind(k string) bool {
	switch k {
	case "tcp", "rs232", "rs485", "rs422", "current_loop", "lon", "unspecified":
		return true
	}
	return false
}

func validFaithfulness(f string) bool {
	switch f {
	case "behaviour-model", "transport-parameters", "byte-faithful", "vendor-verified":
		return true
	}
	return false
}

func validStatus(s string) bool {
	switch s {
	case "implemented", "partial", "data-only", "blocked":
		return true
	}
	return false
}
