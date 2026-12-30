package selection_test

import (
	"math/rand/v2"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/selection/squaretest"
)

// Second review of the cures (ad5): the index against the walk through everything, with any field of the input replaced by any
// other value of its type that is in the input, or by an edge value. The generator of the author breaks sixteen things by name;
// this one does not know what a field means.

// rc2Values are all places in v that can be set, by their type.
func rc2Values(v reflect.Value, out map[reflect.Type][]reflect.Value) {
	if v.CanSet() {
		out[v.Type()] = append(out[v.Type()], v)
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() && v.Type() != reflect.TypeFor[*record.Adoption]() {
			rc2Values(v.Elem(), out)
		}
	case reflect.Slice:
		for i := range v.Len() {
			rc2Values(v.Index(i), out)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			rc2Values(v.Field(i), out)
		}
	}
}

func rc2Breaks(r *rand.Rand, in *selection.Input) {
	all := map[reflect.Type][]reflect.Value{}
	rc2Values(reflect.ValueOf(in).Elem(), all)
	types := []reflect.Type{reflect.TypeFor[uint64](), reflect.TypeFor[record.NormalRef](), reflect.TypeFor[record.Launch](), reflect.TypeFor[record.OriginStream](),
		reflect.TypeFor[bool](), reflect.TypeFor[string](), reflect.TypeFor[selection.OwnWrites](), reflect.TypeFor[selection.FrontierBasis](), reflect.TypeFor[record.UUID](),
		reflect.TypeFor[*record.Adoption](), reflect.TypeFor[record.Hash](), reflect.TypeFor[uint8](), reflect.TypeFor[selection.End](), reflect.TypeFor[selection.Choice](), reflect.TypeFor[selection.Selection](),
		reflect.TypeFor[selection.Grant](), reflect.TypeFor[selection.Adoption](), reflect.TypeFor[record.SourceCoverage](), reflect.TypeFor[*selection.LostSequencer](), reflect.TypeFor[selection.Disk](), reflect.TypeFor[selection.Equivalent]()}
	places := all[types[r.IntN(len(types))]]
	if len(places) == 0 {
		return
	}
	at, from := places[r.IntN(len(places))], places[r.IntN(len(places))]
	value := reflect.New(at.Type()).Elem()
	value.Set(from)
	switch at.Kind() {
	case reflect.Uint64:
		if r.IntN(2) == 0 {
			value.SetUint([]uint64{0, 1, at.Uint() + 1, at.Uint() - 1, uint64(r.IntN(12))}[r.IntN(5)])
		}
		if value.Uint() > 1<<20 { // the frontier is walked through
			value.SetUint(3)
		}
	case reflect.Uint8:
		value.SetUint(uint64(r.IntN(6)))
	case reflect.Bool:
		value.SetBool(!at.Bool())
	case reflect.String:
		value.SetString([]string{"", "mark"}[r.IntN(2)])
	}
	at.Set(value)
}

func TestReviewRC2TheIndexOverAnyInput(t *testing.T) {
	ready, cut, seen := 0, 0, map[selection.Reason]int{}
	for seed := range uint64(60000) {
		r := newRandom(1<<32 + seed)
		slots := uint64(1 + r.IntN(7))
		for k := range slots {
			r.slot(k + 1)
		}
		r.closes(slots)
		for _, l := range r.in.Reports { // reports with sources, as real ones have
			c := l.(selection.CloseReport)
			for _, s := range r.in.Sources {
				if s.Stream.Origin == c.Origin.Node {
					c.Frontiers = append(c.Frontiers, record.NormalFrontier{Stream: s.Stream, Sources: []record.SourceCoverage{s}})
				}
			}
		}
		for range r.IntN(6) {
			if r.IntN(3) == 0 && len(r.in.Choices)*len(r.in.Sources)*len(r.in.Grants) > 0 {
				r.breaks()
			} else {
				rc2Breaks(r.Rand, &r.in)
			}
		}
		if r.in.Frontier.Through > 1<<20 || r.in.Base > 1<<20 {
			continue
		}
		d := squaretest.Same(t, r.in)
		if d.Ready() {
			ready, cut = ready+1, cut+len(d.Cut)
		}
		for _, b := range d.Blocks {
			seen[b.Reason]++
		}
	}
	t.Logf("%d with a cut (%d slots); blocks: %v", ready, cut, seen)
	if ready < 2000 || len(seen) < 8 {
		t.Fatal("too few kinds of answers")
	}
}
