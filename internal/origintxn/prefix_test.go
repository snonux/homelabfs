package origintxn

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// runningPrefix is a place behind the first transaction of an authority that went on with a
// second one, and the evidence of that authority while it runs.
func runningPrefix(t *testing.T) (RecoverInput, Prefix, record.MixedChain) {
	t.Helper()
	c, whole, _ := insideCheckpoint(t)
	w := mixedWorld(t)
	w.submit(w.lw, 2)
	w.settle()
	in := RecoverInput{Successor: whole.Predecessors[0], Baseline: whole.Baseline, OwnWrites: true, OthersWrites: true}
	for _, s := range mixedView(t, w).Streams {
		i := slices.IndexFunc(in.Journals, func(j Journal) bool { return j.Node == s.Stream.Origin })
		if i < 0 {
			i, in.Journals = len(in.Journals), append(in.Journals, Journal{Node: s.Stream.Origin})
		}
		in.Journals[i].Frames = append(in.Journals[i].Frames, s.Frames...)
	}
	return in, Prefix{Cut: c.Manifest.Cut, Sources: c.Manifest.Sources}, c.Mixed
}

func TestAPrefixNeedsNoSeal(t *testing.T) {
	in, p, facts := runningPrefix(t)
	r, err := RecoverPrefix(in, p)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.CheckpointFacts(p.Cut); !reflect.DeepEqual(got, facts) {
		t.Fatalf("other facts than those of the checkpoint there:\n%+v\n%+v", got, facts)
	}
	if len(r.Effects()) != 1 || len(r.Volatile()) != 0 {
		t.Fatalf("%d effects, %d copies to keep", len(r.Effects()), len(r.Volatile()))
	}
	if m, err := r.StartFacts(p.Cut, nil); err != nil || m.Version != 3 || m.Inside == nil || m.Inside.Baseline != in.Baseline {
		t.Fatalf("the start inside the authority: %+v %v", m, err)
	}
	if _, err := NewSuccessor(Config{Authority: in.Successor}, r); err == nil {
		t.Fatal("a prefix started a successor")
	}
}

func TestRefusedPrefixes(t *testing.T) {
	for name, x := range map[string]struct {
		want string
		is   error
		edit func(*RecoverInput, *Prefix)
	}{
		"another authority":        {"another authority", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Cut.Slot.Authority[0]++ }},
		"no slot":                  {"another authority", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Cut.Slot.Serial = 0 }},
		"a slot more":              {"slots and", ErrWaiting, func(_ *RecoverInput, p *Prefix) { p.Cut.Slot.Serial++ }},
		"a slot less":              {"behind its place", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Cut.Slot.Serial-- }},
		"another certificate":      {"as A certified it", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Cut.Certificate.SHA256[0]++ }},
		"a source twice":           {"no stream of the authority", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Sources = append(p.Sources, p.Sources[0]) }},
		"a foreign source":         {"no stream of the authority", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Sources[0].Stream.Epoch++ }},
		"a later beginning":        {"no stream of the authority", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Sources[0].Anchor++ }},
		"a source without its end": {"no stream of the authority", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Sources[0].Last = nil }},
		"another end": {"not whole", ErrWaiting, func(_ *RecoverInput, p *Prefix) {
			last := *p.Sources[0].Last
			last.SHA256[0]++
			p.Sources[0].Last = &last
		}},
		"a source omitted":             {"omits stream", ErrContradiction, func(_ *RecoverInput, p *Prefix) { p.Sources = p.Sources[1:] }},
		"an end that is not there yet": {"not whole", ErrWaiting, func(_ *RecoverInput, p *Prefix) { p.Sources[0].Through += 1 << 20 }},
		"a journal missing":            {"no journal of the admitted", ErrWaiting, func(in *RecoverInput, _ *Prefix) { in.Journals = in.Journals[1:] }},
		"a journal emptied":            {"no journal has stream", ErrWaiting, func(in *RecoverInput, _ *Prefix) { in.Journals[0].Frames = nil }},
		"a journal of a node that was not admitted": {"did not admit", ErrContradiction, func(in *RecoverInput, _ *Prefix) {
			other := Journal{Node: in.Journals[0].Node, Frames: in.Journals[0].Frames[:1]}
			other.Node[0]++
			in.Journals = append(in.Journals, other)
		}},
		"a hole": {"not whole", ErrWaiting, func(in *RecoverInput, _ *Prefix) { in.Journals[0].Frames = in.Journals[0].Frames[1:] }},
		"a frame twice": {"one journal position", ErrContradiction, func(in *RecoverInput, _ *Prefix) {
			in.Journals[0].Frames = append(in.Journals[0].Frames, in.Journals[0].Frames[0])
		}},
		"a node that was not admitted": {"no journal of the admitted", ErrWaiting, func(in *RecoverInput, _ *Prefix) { in.Journals[0].Node[0]++ }},
		"a checkpoint":                 {"as evidence for a prefix", ErrUnsupported, func(in *RecoverInput, _ *Prefix) { in.Checkpoint = &record.MixedClosureCheckpoint{} }},
		"another baseline":             {"rests on another history", ErrContradiction, func(in *RecoverInput, _ *Prefix) { in.Baseline[0]++ }},
	} {
		in, p, _ := runningPrefix(t)
		slices.SortStableFunc(p.Sources, func(a, b record.SourceCut) int { return int(b.Through) - int(a.Through) }) //nolint:gosec // small: the first one has frames
		slices.SortStableFunc(in.Journals, func(a, b Journal) int { return len(b.Frames) - len(a.Frames) })
		p.Sources, in.Journals = slices.Clone(p.Sources), slices.Clone(in.Journals)
		x.edit(&in, &p)
		if _, err := RecoverPrefix(in, p); !errors.Is(err, x.is) || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What no journal of today shows, but a build that writes certificates later could: a slot whose
// certificate is not within the prefix, and a place that A certified in another frame.
func TestAPrefixNeedsEachCertificate(t *testing.T) {
	for name, x := range map[string]struct {
		want string
		edit func(*lineage)
	}{
		"as it is":                          {"", func(*lineage) {}},
		"a grant that is not in the ledger": {"not in the ledger", func(c *lineage) { c.ledger[0].ref.Sequence++ }},
		"a slot that rests on another certificate": {"does not rest on", func(c *lineage) {
			g := c.grants[c.cut[1].Grant]
			before := *g.header.Predecessor
			before.Certificate.Sequence++
			g.header.Predecessor = &before
			c.grants[c.cut[1].Grant] = g
		}},
		"no certificate for the first slot": {"no certificate for slot 1", func(c *lineage) { delete(c.certificates, c.cut[0].Grant) }},
		"another certificate at the place": {"names another certificate", func(c *lineage) {
			last := c.certificates[c.cut[len(c.cut)-1].Grant]
			last[0].ref.Sequence++
		}},
	} {
		in, p, _ := runningPrefix(t)
		hash, err := record.NormalAuthorityHash(in.Successor)
		if err != nil {
			t.Fatal(err)
		}
		own, err := p.evidence(&in, hash, nil)
		if err != nil {
			t.Fatal(err)
		}
		chains, _, err := readLineages(own)
		if err != nil {
			t.Fatal(err)
		}
		c := chains[0]
		if err := c.choose(own, in.Baseline, nil); err != nil {
			t.Fatal(err)
		}
		x.edit(c)
		if err := p.reached(c); (err == nil) != (x.want == "") || err != nil && !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
