package proxy

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"aiseed.ai/aiseed/internal/inferencemetrics"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

// The gateway's own exposition for an external Prometheus (see
// /metrics in api). It renders the accounting counters as they are - the same
// cumulative numbers a flush hands to the metrics store - rather than reading
// the store back: the store holds one sample per 10s flush, so a scrape that
// read it would see the same point twice whenever the scrape interval is
// shorter than the flush interval, and rate() over that is wrong. Rendering
// the live counters makes the scrape interval, not the flush interval, the
// resolution.
//
// Only the gateway's counters are exposed here. Engine, GPU and node series
// arrive from the agents through the metrics store and carry a per-scrape
// timestamp of their own; exposing them from a second place would duplicate a
// series with two different staleness semantics. They stay available through
// the metrics query API.

// gatewaySeriesDefinitions is the gateway vocabulary keyed by stored series
// name, for the TYPE and HELP a family is declared with.
var gatewaySeriesDefinitions = func() map[string]inferencemetrics.Definition {
	out := make(map[string]inferencemetrics.Definition)
	for _, d := range inferencemetrics.GatewayDefinitions() {
		out[d.Series()] = d.Definition
	}
	return out
}()

// WritePrometheus writes the gateway's counters in the Prometheus text
// exposition format, version 0.0.4. A nil Proxy writes nothing; an unset
// accountant still contributes the gateway's operational series
// (operational_metrics.go), which belong to the process rather than to
// accounting.
//
// extra lets the assembly add counters that live outside the gateway - the
// request store's ingest counters, which say whether records are being
// dropped - without this package learning about their owner.
func (p *Proxy) WritePrometheus(w io.Writer, extra ...func() []tsdb.Sample) error {
	if p == nil {
		return nil
	}
	samples := p.acct.PrometheusSamples()
	samples = append(samples, p.operationalSamples()...)
	for _, source := range extra {
		if source != nil {
			samples = append(samples, source()...)
		}
	}
	return writePrometheusText(w, samples)
}

// writePrometheusText renders samples grouped by metric family. A family with
// a _bucket series is declared as a histogram and its _sum/_count are part of
// it; any other series stands alone, typed by the vocabulary or, for the
// gateway's own routing and drop counters, by its _total suffix.
func writePrometheusText(w io.Writer, samples []tsdb.Sample) error {
	if len(samples) == 0 {
		return nil
	}
	bySeries := make(map[string][]tsdb.Sample, len(samples))
	for _, s := range samples {
		bySeries[s.Metric] = append(bySeries[s.Metric], s)
	}
	histogramFamilies := make(map[string]bool)
	for series := range bySeries {
		if family, ok := strings.CutSuffix(series, "_bucket"); ok {
			histogramFamilies[family] = true
		}
	}
	series := make([]string, 0, len(bySeries))
	for name := range bySeries {
		series = append(series, name)
	}
	// Sorted so the output is stable between scrapes: a diff of two responses
	// then shows what changed in the numbers, not in the order.
	sort.Strings(series)

	bw := bufio.NewWriter(w)
	declared := make(map[string]bool, len(series))
	for _, name := range series {
		if family, kind := prometheusDeclaration(name, histogramFamilies); family != "" && !declared[family] {
			declared[family] = true
			if _, err := fmt.Fprintf(bw, "# HELP %s %s\n# TYPE %s %s\n", family, prometheusHelp(family, kind), family, kind); err != nil {
				return err
			}
		}
		batch := bySeries[name]
		sort.Slice(batch, func(i, j int) bool {
			return prometheusLabels(batch[i].Labels) < prometheusLabels(batch[j].Labels)
		})
		for _, s := range batch {
			if _, err := bw.WriteString(prometheusSample(s)); err != nil {
				return err
			}
		}
	}
	return bw.Flush()
}

// prometheusDeclaration names the family a stored series belongs to and the
// type to declare it with. An empty family means an enclosing histogram
// already declared it, so this series must not declare it again.
func prometheusDeclaration(series string, histogramFamilies map[string]bool) (family, kind string) {
	if family, ok := strings.CutSuffix(series, "_bucket"); ok {
		return family, string(inferencemetrics.Histogram)
	}
	for _, suffix := range []string{"_sum", "_count"} {
		if family, ok := strings.CutSuffix(series, suffix); ok && histogramFamilies[family] {
			return "", ""
		}
	}
	return series, prometheusKind(series)
}

// prometheusKind types a series the vocabulary does not name. Everything the
// gateway counts itself is a counter - the routing, retry and drop counts and
// the sum/count halves of a histogram no bucket accompanies (PD's prefill
// duration) - so only a series with no counting suffix falls back to gauge.
func prometheusKind(series string) string {
	if definition, ok := gatewaySeriesDefinitions[series]; ok {
		return string(definition.Kind)
	}
	for _, suffix := range []string{"_total", "_sum", "_count"} {
		if strings.HasSuffix(series, suffix) {
			return string(inferencemetrics.Counter)
		}
	}
	return string(inferencemetrics.Gauge)
}

func prometheusHelp(family, kind string) string {
	if definition, ok := gatewaySeriesDefinitions[family]; ok {
		return "Gateway " + string(definition.Kind) + " in " + definition.Unit + "."
	}
	if !strings.HasPrefix(family, inferencemetrics.GatewayPrefix) {
		// The assembly's own counters (the request store's ingest counts):
		// they are on this endpoint but they are not the gateway's.
		return "Server " + kind + "."
	}
	return "Gateway " + kind + "."
}

func prometheusSample(s tsdb.Sample) string {
	var b strings.Builder
	b.WriteString(s.Metric)
	if labels := prometheusLabels(s.Labels); labels != "" {
		b.WriteByte('{')
		b.WriteString(labels)
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(strconv.FormatFloat(s.Value, 'g', -1, 64))
	b.WriteByte('\n')
	return b.String()
}

// prometheusLabels renders a label set the way the format wants it: sorted by
// name, escaped, comma-separated. It is also the sort key for samples of one
// series.
func prometheusLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, key := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(key)
		b.WriteString(`="`)
		b.WriteString(prometheusEscape(labels[key]))
		b.WriteByte('"')
	}
	return b.String()
}

// prometheusEscape escapes a label value per the text format: backslash,
// double quote and newline. Anything else passes through unchanged.
func prometheusEscape(value string) string {
	if !strings.ContainsAny(value, "\\\"\n") {
		return value
	}
	var b strings.Builder
	b.Grow(len(value) + 4)
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
