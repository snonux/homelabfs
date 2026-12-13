package metrics

import (
	"strconv"
	"strings"
)

// Parse reads the strict subset of the text exposition format that Encode
// writes: every family has at most one HELP line followed by exactly one TYPE
// line (gauge or counter) and then only its own samples; no timestamps, no
// other comments, no blank lines, and the text ends with a newline. The
// bridge parses daemon replies with it before merging. The result is
// validated like Encode's input.
func Parse(text []byte) ([]Family, error) {
	s := string(text)
	if s == "" {
		return nil, nil
	}
	if !strings.HasSuffix(s, "\n") {
		return nil, invalid("exposition lacks a final newline")
	}
	p := parser{}
	for i, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if err := p.line(line); err != nil {
			return nil, invalid("line %d: %v", i+1, err)
		}
	}
	if p.help != nil {
		return nil, invalid("HELP without TYPE")
	}
	if err := validateFamilies(p.fams); err != nil {
		return nil, err
	}
	return p.fams, nil
}

type parser struct {
	fams []Family
	help *Family // a HELP line awaiting its TYPE
	seen map[string]bool
}

func (p *parser) line(l string) error {
	switch {
	case strings.HasPrefix(l, "# HELP "):
		return p.helpLine(strings.TrimPrefix(l, "# HELP "))
	case strings.HasPrefix(l, "# TYPE "):
		return p.typeLine(strings.TrimPrefix(l, "# TYPE "))
	case l == "" || strings.HasPrefix(l, "#"):
		return invalid("unexpected line %q", l)
	}
	if p.help != nil || len(p.fams) == 0 {
		return invalid("sample before TYPE")
	}
	return p.sample(l)
}

func (p *parser) helpLine(rest string) error {
	name, text, _ := strings.Cut(rest, " ")
	if p.help != nil || p.seen[name] {
		return invalid("misplaced HELP for %q", name)
	}
	h, err := unescape(text, false)
	if err != nil {
		return err
	}
	p.help = &Family{Name: name, Help: h}
	return nil
}

func (p *parser) typeLine(rest string) error {
	name, typ, ok := strings.Cut(rest, " ")
	if !ok || p.seen[name] || (p.help != nil && p.help.Name != name) {
		return invalid("misplaced TYPE for %q", name)
	}
	f := Family{Name: name}
	if p.help != nil {
		f = *p.help
		p.help = nil
	}
	switch typ {
	case "gauge":
		f.Type = Gauge
	case "counter":
		f.Type = Counter
	default:
		return invalid("type %q", typ)
	}
	if p.seen == nil {
		p.seen = map[string]bool{}
	}
	p.seen[name] = true
	p.fams = append(p.fams, f)
	return nil
}

func (p *parser) sample(l string) error {
	f := &p.fams[len(p.fams)-1]
	rest, ok := strings.CutPrefix(l, f.Name)
	if !ok {
		return invalid("sample %q outside its family", l)
	}
	var labels []Label
	if strings.HasPrefix(rest, "{") {
		var err error
		if labels, rest, err = parseLabels(rest[1:]); err != nil {
			return err
		}
	}
	val, ok := strings.CutPrefix(rest, " ")
	if !ok || strings.Contains(val, " ") {
		return invalid("sample %q: want one value and no timestamp", l)
	}
	v, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return invalid("value %q", val)
	}
	f.Samples = append(f.Samples, Sample{Labels: labels, Value: v})
	return nil
}

// parseLabels reads `a="x",b="y"}` and returns the remainder after `}`.
func parseLabels(s string) ([]Label, string, error) {
	var out []Label
	for {
		if rest, ok := strings.CutPrefix(s, "}"); ok {
			return out, rest, nil
		}
		if len(out) > 0 {
			var ok bool
			if s, ok = strings.CutPrefix(s, ","); !ok {
				return nil, "", invalid("label separator")
			}
		}
		name, rest, ok := strings.Cut(s, `="`)
		if !ok {
			return nil, "", invalid("label pair")
		}
		end := closingQuote(rest)
		if end < 0 {
			return nil, "", invalid("unterminated label value")
		}
		v, err := unescape(rest[:end], true)
		if err != nil {
			return nil, "", err
		}
		out = append(out, Label{Name: name, Value: v})
		s = rest[end+1:]
	}
}

func closingQuote(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

// unescape reverses escapeLabel (quote true) or escapeHelp.
func unescape(s string, quote bool) (string, error) {
	if !strings.Contains(s, `\`) {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i++; i == len(s) {
			return "", invalid("trailing backslash")
		}
		switch {
		case s[i] == '\\':
			b.WriteByte('\\')
		case s[i] == 'n':
			b.WriteByte('\n')
		case s[i] == '"' && quote:
			b.WriteByte('"')
		default:
			return "", invalid("escape \\%c", s[i])
		}
	}
	return b.String(), nil
}
