package metrics

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrInvalid marks families or inputs that cannot be exposed.
var ErrInvalid = errors.New("metrics: invalid")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// Type is a metric family type. Only gauges and counters are used; SN13 adds
// no histograms (Observability.md, "Not covered").
type Type uint8

// Family types.
const (
	Gauge Type = iota + 1
	Counter
)

func (t Type) String() string {
	switch t {
	case Gauge:
		return "gauge"
	case Counter:
		return "counter"
	}
	return "untyped"
}

// Label is one label pair.
type Label struct{ Name, Value string }

// Sample is one series value without a timestamp.
type Sample struct {
	Labels []Label
	Value  float64
}

// Family is one metric family: one HELP, one TYPE and its samples.
type Family struct {
	Name, Help string
	Type       Type
	Samples    []Sample
}

// Encode writes families in the given order in the Prometheus text
// exposition format 0.0.4. Within a family the labels of each sample are
// sorted by name and the samples by label set, so equal input always yields
// equal bytes. Encode validates names, labels and duplicates first.
func Encode(fams []Family) ([]byte, error) {
	if err := validateFamilies(fams); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	for _, f := range fams {
		fmt.Fprintf(&buf, "# HELP %s %s\n# TYPE %s %s\n", f.Name, escapeHelp(f.Help), f.Name, f.Type)
		for _, s := range sortedSamples(f.Samples) {
			buf.WriteString(f.Name)
			buf.WriteString(labelKey(s.Labels))
			buf.WriteByte(' ')
			buf.WriteString(formatValue(s.Value))
			buf.WriteByte('\n')
		}
	}
	return buf.Bytes(), nil
}

func validateFamilies(fams []Family) error {
	names := map[string]bool{}
	for _, f := range fams {
		if !validName(f.Name, true) || names[f.Name] {
			return invalid("family name %q", f.Name)
		}
		names[f.Name] = true
		if f.Type != Gauge && f.Type != Counter {
			return invalid("family %s type", f.Name)
		}
		if f.Type == Counter && !strings.HasSuffix(f.Name, "_total") {
			return invalid("counter %s lacks _total", f.Name)
		}
		if !utf8.ValidString(f.Help) {
			return invalid("family %s help", f.Name)
		}
		if err := validateSamples(f); err != nil {
			return err
		}
	}
	return nil
}

func validateSamples(f Family) error {
	sets := map[string]bool{}
	for _, s := range f.Samples {
		seen := map[string]bool{}
		for _, l := range s.Labels {
			if !validName(l.Name, false) || strings.HasPrefix(l.Name, "__") || seen[l.Name] || !utf8.ValidString(l.Value) {
				return invalid("family %s label %q", f.Name, l.Name)
			}
			seen[l.Name] = true
		}
		if k := labelKey(s.Labels); sets[k] {
			return invalid("family %s duplicate series %s", f.Name, k)
		} else {
			sets[k] = true
		}
		if f.Type == Counter && (s.Value < 0 || math.IsNaN(s.Value)) {
			return invalid("counter %s value %v", f.Name, s.Value)
		}
	}
	return nil
}

// validName checks [a-zA-Z_:][a-zA-Z0-9_:]* (colons only in metric names).
func validName(s string, metric bool) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		ok := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (metric && c == ':') || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func sortedLabels(ls []Label) []Label {
	out := slices.Clone(ls)
	slices.SortFunc(out, func(a, b Label) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func sortedSamples(ss []Sample) []Sample {
	out := make([]Sample, len(ss))
	for i, s := range ss {
		out[i] = Sample{Labels: sortedLabels(s.Labels), Value: s.Value}
	}
	slices.SortStableFunc(out, func(a, b Sample) int { return strings.Compare(labelKey(a.Labels), labelKey(b.Labels)) })
	return out
}

// labelKey is the canonical `{a="x",b="y"}` spelling of a label set, sorted
// by name; empty for no labels.
func labelKey(ls []Label) string {
	if len(ls) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, l := range sortedLabels(ls) {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(l.Name)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(l.Value))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func labelValue(ls []Label, name string) (string, bool) {
	for _, l := range ls {
		if l.Name == name {
			return l.Value, true
		}
	}
	return "", false
}

var (
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
)

func escapeHelp(s string) string  { return helpEscaper.Replace(s) }
func escapeLabel(s string) string { return labelEscaper.Replace(s) }

// formatValue spells integers below 2^63 without an exponent and everything
// else in the shortest form Go's parser and Prometheus's both accept.
func formatValue(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case v == math.Trunc(v) && math.Abs(v) < 1e18:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}
