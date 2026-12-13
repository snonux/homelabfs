package metrics

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// aggOp combines several entries that land on one series: streams of one
// origin, incarnations of one replica, or origins folded into _overflow.
type aggOp uint8

const (
	opSum aggOp = iota + 1
	opMin
	opMax
)

// entry is one raw contribution before the origin cap is applied. A poisoned
// entry makes its whole series absent (an unknown part of a total).
type entry struct {
	family string
	origin *record.UUID
	labels []Label
	value  float64
	op     aggOp
	poison bool
}

type cell struct {
	labels []Label
	value  float64
	poison bool
	raws   map[string]bool
}

// builder collects the entries of one volume reply. Collectors add raw
// entries; finish ranks origins, folds the ones beyond the cap into
// _overflow, aggregates and returns families in catalog order.
type builder struct {
	volume  string
	origins []record.UUID // S in registry order
	entries []entry
}

func (b *builder) add(fam string, op aggOp, v float64, labels ...Label) {
	b.entries = append(b.entries, entry{family: fam, labels: labels, value: v, op: op})
}

func (b *builder) addOrigin(fam string, origin record.UUID, op aggOp, v float64, labels ...Label) {
	b.entries = append(b.entries, entry{family: fam, origin: &origin, labels: labels, value: v, op: op})
}

func (b *builder) poisonOrigin(fam string, origin record.UUID, labels ...Label) {
	b.entries = append(b.entries, entry{family: fam, origin: &origin, labels: labels, op: opSum, poison: true})
}

// rankOrigins returns the origins that keep their own label: S in registry
// order first, then origins outside S in byte order, the first limit of them.
func (b *builder) rankOrigins(limit int) map[record.UUID]bool {
	order := slices.Clone(b.origins)
	inS := map[record.UUID]bool{}
	for _, o := range order {
		inS[o] = true
	}
	var extra []record.UUID
	for _, e := range b.entries {
		if e.origin != nil && !inS[*e.origin] && !slices.Contains(extra, *e.origin) {
			extra = append(extra, *e.origin)
		}
	}
	slices.SortFunc(extra, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	order = append(order, extra...)
	keep := map[record.UUID]bool{}
	for _, o := range order[:min(limit, len(order))] {
		keep[o] = true
	}
	return keep
}

// finish aggregates the entries and reports how many series the origin cap
// folded away.
func (b *builder) finish(originCap int) ([]Family, uint64) {
	keep := b.rankOrigins(originCap)
	cells := map[string]map[string]*cell{}
	for _, e := range b.entries {
		labels := append([]Label{{"volume", b.volume}}, e.labels...)
		raw := labelKey(e.labels)
		if e.origin != nil {
			name := overflowOrigin
			if keep[*e.origin] {
				name = e.origin.String()
			}
			labels = append(labels, Label{"origin", name})
			raw += e.origin.String()
		}
		if cells[e.family] == nil {
			cells[e.family] = map[string]*cell{}
		}
		key := labelKey(labels)
		c := cells[e.family][key]
		if c == nil {
			c = &cell{labels: labels, value: e.value, raws: map[string]bool{}}
			cells[e.family][key] = c
		} else {
			c.value = combine(e.op, c.value, e.value)
		}
		c.poison = c.poison || e.poison
		c.raws[raw] = true
	}
	return assemble(cells)
}

func combine(op aggOp, a, b float64) float64 {
	switch op {
	case opMin:
		return min(a, b)
	case opMax:
		return max(a, b)
	}
	return a + b
}

func assemble(cells map[string]map[string]*cell) ([]Family, uint64) {
	var fams []Family
	var folded uint64
	for _, s := range catalog {
		var samples []Sample
		for _, c := range cells[s.name] {
			if v, _ := labelValue(c.labels, "origin"); v == overflowOrigin {
				folded += uint64(len(c.raws) - 1)
			}
			if !c.poison {
				samples = append(samples, Sample{Labels: c.labels, Value: c.value})
			}
		}
		if len(samples) > 0 {
			fams = append(fams, Family{Name: s.name, Help: s.help, Type: s.typ, Samples: sortedSamples(samples)})
		}
	}
	return fams, folded
}

func boolValue(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
