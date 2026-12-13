package metrics

import (
	"math"
	"strings"
	"testing"
)

func TestEncodeGoldenEscapingAndOrder(t *testing.T) {
	fams := []Family{
		{Name: "homelabfs_b_total", Help: "back\\slash and\nnewline", Type: Counter, Samples: []Sample{
			{Labels: []Label{{"volume", "v"}, {"reason", "z"}}, Value: 2},
			{Labels: []Label{{"volume", "v"}, {"reason", "a\"q\\\n"}}, Value: 1e6},
		}},
		{Name: "homelabfs_a", Help: "plain", Type: Gauge, Samples: []Sample{
			{Value: 0.25}, {Labels: []Label{{"x", "1"}}, Value: math.Inf(1)},
		}},
	}
	got, err := Encode(fams)
	if err != nil {
		t.Fatal(err)
	}
	want := `# HELP homelabfs_b_total back\\slash and\nnewline
# TYPE homelabfs_b_total counter
homelabfs_b_total{reason="a\"q\\\n",volume="v"} 1000000
homelabfs_b_total{reason="z",volume="v"} 2
# HELP homelabfs_a plain
# TYPE homelabfs_a gauge
homelabfs_a 0.25
homelabfs_a{x="1"} +Inf
`
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestEncodeRejectsInvalid(t *testing.T) {
	cases := map[string][]Family{
		"bad name":        {{Name: "9bad", Type: Gauge}},
		"bad label":       {{Name: "ok", Type: Gauge, Samples: []Sample{{Labels: []Label{{"__x", "1"}}}}}},
		"label dash":      {{Name: "ok", Type: Gauge, Samples: []Sample{{Labels: []Label{{"a-b", "1"}}}}}},
		"duplicate label": {{Name: "ok", Type: Gauge, Samples: []Sample{{Labels: []Label{{"a", "1"}, {"a", "2"}}}}}},
		"duplicate set":   {{Name: "ok", Type: Gauge, Samples: []Sample{{Labels: []Label{{"a", "1"}}}, {Labels: []Label{{"a", "1"}}}}}},
		"duplicate name":  {{Name: "ok", Type: Gauge}, {Name: "ok", Type: Gauge}},
		"no type":         {{Name: "ok"}},
		"counter suffix":  {{Name: "ok", Type: Counter}},
		"negative count":  {{Name: "ok_total", Type: Counter, Samples: []Sample{{Value: -1}}}},
	}
	for name, fams := range cases {
		if _, err := Encode(fams); err == nil {
			t.Errorf("%s: Encode accepted invalid families", name)
		}
	}
}

func TestParseRoundTrip(t *testing.T) {
	text, err := Exposition(fullInput(), &Drops{}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	fams, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Encode(fams)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(text) {
		t.Fatalf("parse/encode is not the identity:\n%s\n---\n%s", again, text)
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	cases := map[string]string{
		"second type":     "# TYPE a gauge\na 1\n# TYPE a gauge\n",
		"untyped sample":  "a 1\n",
		"interleaved":     "# TYPE a gauge\n# TYPE b gauge\na 1\n",
		"timestamp":       "# TYPE a gauge\na 1 1700000000\n",
		"unterminated":    "# TYPE a gauge\na{x=\"1} 1\n",
		"bad escape":      "# TYPE a gauge\na{x=\"\\t\"} 1\n",
		"bad value":       "# TYPE a gauge\na one\n",
		"duplicate set":   "# TYPE a gauge\na{x=\"1\"} 1\na{x=\"1\"} 2\n",
		"unknown type":    "# TYPE a histogram\n",
		"no final eol":    "# TYPE a gauge\na 1",
		"help after data": "# TYPE a gauge\na 1\n# HELP a late\n",
	}
	for name, text := range cases {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s: Parse accepted %q", name, text)
		}
	}
}

func TestFormatValue(t *testing.T) {
	for v, want := range map[float64]string{0: "0", 3: "3", -2: "-2", 0.5: "0.5", 1 << 53: "9007199254740992", 1e20: "1e+20"} {
		if got := formatValue(v); got != want {
			t.Errorf("formatValue(%v) = %q, want %q", v, got, want)
		}
	}
	if formatValue(math.NaN()) != "NaN" || formatValue(math.Inf(-1)) != "-Inf" {
		t.Error("special values")
	}
	if strings.Contains(formatValue(123456789), "e") {
		t.Error("integers must not use exponent form")
	}
}
