// SPDX-License-Identifier: Apache-2.0
package metrics_test

import (
	"strings"
	"testing"

	"github.com/sulthonzh/forecourt-sim/internal/metrics"
)

// TestRenderShape pins the full text of one render: families sorted
// by name, HELP and TYPE before the samples, samples sorted by label
// values, labels sorted by name, and a family with no series still
// emitting its metadata lines.
func TestRenderShape(t *testing.T) {
	fams := []metrics.Family{
		{
			Name: "forecourt_sim_messages_total",
			Help: "wire messages per surface and direction",
			Type: "counter",
			Samples: []metrics.Sample{
				{Labels: []metrics.Label{{Name: "surface", Value: "payment"}, {Name: "dir", Value: "in"}}, Value: 2},
				{Labels: []metrics.Label{{Name: "surface", Value: "fcc"}, {Name: "dir", Value: "in"}}, Value: 7},
			},
		},
		{
			Name: "forecourt_sim_fcc_muted",
			Help: "the fcc_mute fault state (1 on, 0 off)",
			Type: "gauge",
			Samples: []metrics.Sample{
				{Value: 1},
			},
		},
		{Name: "forecourt_sim_shed_total", Help: "none yet", Type: "counter"},
	}
	want := strings.Join([]string{
		"# HELP forecourt_sim_fcc_muted the fcc_mute fault state (1 on, 0 off)",
		"# TYPE forecourt_sim_fcc_muted gauge",
		"forecourt_sim_fcc_muted 1",
		"# HELP forecourt_sim_messages_total wire messages per surface and direction",
		"# TYPE forecourt_sim_messages_total counter",
		`forecourt_sim_messages_total{dir="in",surface="fcc"} 7`,
		`forecourt_sim_messages_total{dir="in",surface="payment"} 2`,
		"# HELP forecourt_sim_shed_total none yet",
		"# TYPE forecourt_sim_shed_total counter",
		"",
	}, "\n")
	if got := string(metrics.Render(fams)); got != want {
		t.Fatalf("render differs:\nwant:\n%s\ngot:\n%s", want, got)
	}
}

// TestRenderEscapesLabelValuesAndHelp: label values escape the
// backslash, the double quote and the newline; help text escapes the
// backslash and the newline.
func TestRenderEscapesLabelValuesAndHelp(t *testing.T) {
	fams := []metrics.Family{{
		Name: "esc",
		Help: "line one\nline two\\",
		Type: "gauge",
		Samples: []metrics.Sample{{
			Labels: []metrics.Label{{Name: "l", Value: `a\b"c` + "\n"}},
			Value:  3,
		}},
	}}
	want := "# HELP esc line one\\nline two\\\\\n# TYPE esc gauge\nesc{l=\"a\\\\b\\\"c\\n\"} 3\n"
	if got := string(metrics.Render(fams)); got != want {
		t.Fatalf("escape render differs:\nwant %q\ngot  %q", want, got)
	}
}

// TestCounterVecWithAndFamily: With returns the same counter for the
// same label values, creates series on demand, the family renders
// sorted with the counter type, and a values count that does not
// match the declared labels is a silent no-op (a hidden series, not
// a crash).
func TestCounterVecWithAndFamily(t *testing.T) {
	v := metrics.NewCounterVec("forecourt_sim_shed_total", "shed connections", "listener")
	v.With("payment").Add(2)
	v.With("payment").Inc()
	v.With("fcc").Inc()
	fam := v.Family()
	if fam.Name != "forecourt_sim_shed_total" || fam.Type != "counter" || len(fam.Samples) != 2 {
		t.Fatalf("family: %+v", fam)
	}
	if got := fam.Samples[0].Labels[0].Value; got != "fcc" {
		t.Fatalf("first sample must be fcc, got %q", got)
	}
	if got := fam.Samples[0].Value; got != 1 {
		t.Fatalf("fcc must count 1, got %d", got)
	}
	if got := fam.Samples[1].Labels[0].Value; got != "payment" {
		t.Fatalf("second sample must be payment, got %q", got)
	}
	if got := fam.Samples[1].Value; got != 3 {
		t.Fatalf("payment must count 3, got %d", got)
	}
	var wrong *metrics.Counter = v.With("one", "two")
	wrong.Inc()
	wrong.Add(5)
	if got := wrong.Value(); got != 0 {
		t.Fatalf("a mislabelled With must stay at 0, got %d", got)
	}
}

// TestGaugeFamilyReadsAtRenderTime: the gauge reader runs when the
// family is built, so a scrape sees the live value; a family declared
// without labels holds a single series.
func TestGaugeFamilyReadsAtRenderTime(t *testing.T) {
	g := metrics.NewGaugeFamily("forecourt_sim_conns", "connections", "listener")
	n := int64(5)
	g.Observe([]string{"fcc"}, func() int64 { return n })
	n = 6
	fam := g.Family()
	if fam.Type != "gauge" || len(fam.Samples) != 1 || fam.Samples[0].Value != 6 {
		t.Fatalf("gauge family: %+v", fam)
	}
	if got := fam.Samples[0].Labels[0]; got.Name != "listener" || got.Value != "fcc" {
		t.Fatalf("gauge labels: %+v", got)
	}
	solo := metrics.NewGaugeFamily("forecourt_sim_inflight", "in flight")
	solo.Observe(nil, func() int64 { return 2 })
	want := "# HELP forecourt_sim_inflight in flight\n# TYPE forecourt_sim_inflight gauge\nforecourt_sim_inflight 2\n"
	if got := string(metrics.Render([]metrics.Family{solo.Family()})); got != want {
		t.Fatalf("label-free render: want %q, got %q", want, got)
	}
}
