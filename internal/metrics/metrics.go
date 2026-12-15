// SPDX-License-Identifier: Apache-2.0
// Package metrics renders the Prometheus text exposition format
// 0.0.4 by hand: counter vectors, gauge families, label escaping and
// sorted output. Standard library only; no client library.
package metrics

import (
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Label is one label pair of a sample.
type Label struct {
	Name  string
	Value string
}

// Sample is one exported series value.
type Sample struct {
	Labels []Label
	Value  int64
}

// Family is one metric family: the HELP and TYPE metadata and its
// samples. Type is "counter" or "gauge"; every named series in this
// repository is one of the two.
type Family struct {
	Name    string
	Help    string
	Type    string
	Samples []Sample
}

// Counter is an incrementing counter safe for concurrent use. A nil
// Counter is silent, so a mislabelled With call hides the series
// instead of crashing the process.
type Counter struct {
	mu sync.Mutex
	v  int64
}

// Inc adds one.
func (c *Counter) Inc() { c.Add(1) }

// Add adds n.
func (c *Counter) Add(n int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.v += n
	c.mu.Unlock()
}

// Value is the current count.
func (c *Counter) Value() int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v
}

// seriesKey joins label values into a map key; \xff cannot appear in
// the repository's label values (fixed identifiers).
func seriesKey(values []string) string { return strings.Join(values, "\xff") }

// CounterVec is a counter partitioned by label values.
type CounterVec struct {
	name   string
	help   string
	labels []string

	mu     sync.Mutex
	series map[string]*vecSeries
}

type vecSeries struct {
	values []string
	c      Counter
}

// NewCounterVec builds a counter family; labels names the partition
// labels in declaration order.
func NewCounterVec(name, help string, labels ...string) *CounterVec {
	return &CounterVec{name: name, help: help, labels: labels, series: map[string]*vecSeries{}}
}

// With returns the counter of one series, created on first use. A
// values count that does not match the declared labels returns nil
// (a silent no-op counter).
func (v *CounterVec) With(values ...string) *Counter {
	if len(values) != len(v.labels) {
		return nil
	}
	key := seriesKey(values)
	v.mu.Lock()
	defer v.mu.Unlock()
	s := v.series[key]
	if s == nil {
		vals := make([]string, len(values))
		copy(vals, values)
		s = &vecSeries{values: vals}
		v.series[key] = s
	}
	return &s.c
}

// Family is the vec at its current counts, samples sorted by label
// values.
func (v *CounterVec) Family() Family {
	v.mu.Lock()
	series := make([]*vecSeries, 0, len(v.series))
	for _, s := range v.series {
		series = append(series, s)
	}
	v.mu.Unlock()
	fam := Family{Name: v.name, Help: v.help, Type: "counter"}
	for _, s := range series {
		labels := make([]Label, len(v.labels))
		for i, name := range v.labels {
			labels[i] = Label{Name: name, Value: s.values[i]}
		}
		fam.Samples = append(fam.Samples, Sample{Labels: labels, Value: s.c.Value()})
	}
	sort.SliceStable(fam.Samples, func(i, j int) bool {
		return lessLabels(fam.Samples[i].Labels, fam.Samples[j].Labels)
	})
	return fam
}

// GaugeFamily is a set of gauge series whose values are read when
// the family is built, so a scrape sees the live value.
type GaugeFamily struct {
	name   string
	help   string
	labels []string

	mu     sync.Mutex
	series map[string]*gaugeSeries
}

type gaugeSeries struct {
	values []string
	read   func() int64
}

// NewGaugeFamily builds a gauge family with no series yet.
func NewGaugeFamily(name, help string, labels ...string) *GaugeFamily {
	return &GaugeFamily{name: name, help: help, labels: labels, series: map[string]*gaugeSeries{}}
}

// Observe registers one series; a later Observe with the same values
// replaces the reader. A nil reader or a values count that does not
// match the declared labels is ignored.
func (g *GaugeFamily) Observe(values []string, read func() int64) {
	if read == nil || len(values) != len(g.labels) {
		return
	}
	vals := make([]string, len(values))
	copy(vals, values)
	g.mu.Lock()
	g.series[seriesKey(vals)] = &gaugeSeries{values: vals, read: read}
	g.mu.Unlock()
}

// Family is the gauge family at its current readings, samples sorted
// by label values.
func (g *GaugeFamily) Family() Family {
	g.mu.Lock()
	series := make([]*gaugeSeries, 0, len(g.series))
	for _, s := range g.series {
		series = append(series, s)
	}
	g.mu.Unlock()
	fam := Family{Name: g.name, Help: g.help, Type: "gauge"}
	for _, s := range series {
		labels := make([]Label, len(g.labels))
		for i, name := range g.labels {
			labels[i] = Label{Name: name, Value: s.values[i]}
		}
		fam.Samples = append(fam.Samples, Sample{Labels: labels, Value: s.read()})
	}
	sort.SliceStable(fam.Samples, func(i, j int) bool {
		return lessLabels(fam.Samples[i].Labels, fam.Samples[j].Labels)
	})
	return fam
}

// Render writes families as Prometheus text 0.0.4: families sorted
// by name, the HELP and TYPE lines before the samples, samples
// sorted by their label values, labels sorted by name, label values
// escaped (backslash, double quote, newline) and help text escaped
// (backslash, newline).
func Render(families []Family) []byte {
	fams := make([]Family, len(families))
	copy(fams, families)
	sort.SliceStable(fams, func(i, j int) bool { return fams[i].Name < fams[j].Name })
	var b strings.Builder
	for _, f := range fams {
		if f.Help != "" {
			b.WriteString("# HELP ")
			b.WriteString(f.Name)
			b.WriteString(" ")
			b.WriteString(helpEscaper.Replace(f.Help))
			b.WriteByte('\n')
		}
		b.WriteString("# TYPE ")
		b.WriteString(f.Name)
		b.WriteString(" ")
		b.WriteString(f.Type)
		b.WriteByte('\n')
		samples := make([]Sample, len(f.Samples))
		copy(samples, f.Samples)
		sort.SliceStable(samples, func(i, j int) bool {
			return lessLabels(samples[i].Labels, samples[j].Labels)
		})
		for _, s := range samples {
			writeSample(&b, f.Name, s)
		}
	}
	return []byte(b.String())
}

// lessLabels orders two label sets by their label values (the label
// names within one sample are already fixed by the family).
func lessLabels(a, b []Label) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i].Value != b[i].Value {
			return a[i].Value < b[i].Value
		}
	}
	return len(a) < len(b)
}

func writeSample(b *strings.Builder, name string, s Sample) {
	b.WriteString(name)
	if len(s.Labels) > 0 {
		labels := make([]Label, len(s.Labels))
		copy(labels, s.Labels)
		sort.SliceStable(labels, func(i, j int) bool { return labels[i].Name < labels[j].Name })
		b.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(l.Name)
			b.WriteString(`="`)
			b.WriteString(labelEscaper.Replace(l.Value))
			b.WriteByte('"')
		}
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(strconv.FormatInt(s.Value, 10))
	b.WriteByte('\n')
}

var (
	labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
)
