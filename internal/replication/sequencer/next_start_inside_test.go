package sequencer_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// behindIt is what the authority in.Successor has while it runs once all below its start s is
// trimmed: of each stream the frame at the cut of s, and what comes after it.
func behindIt(t *testing.T, in origintxn.RecoverInput, s *origintxn.Start) origintxn.RecoverInput {
	t.Helper()
	in.Start, in.Witnesses, in.Equivalents, in.Baseline = s, nil, nil, record.Hash{0xee}
	in.Journals = slices.Clone(in.Journals)
	for i, j := range in.Journals {
		in.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			n := slices.IndexFunc(s.Checkpoint.Manifest.Sources, func(x record.SourceCut) bool { return x.Stream == ref.Stream })
			return ref.Stream.Epoch < in.Successor.Volumes[0].Epoch || n >= 0 && ref.Sequence < s.Checkpoint.Manifest.Sources[n].Through
		})
	}
	return in
}

// from is the place p with each stream read from the cut of s on.
func from(p origintxn.Prefix, s *origintxn.Start) origintxn.Prefix {
	p.Sources = slices.Clone(p.Sources)
	for i := range p.Sources {
		for _, x := range s.Checkpoint.Manifest.Sources {
			if x.Stream == p.Sources[i].Stream {
				p.Sources[i].Anchor = max(x.Through, 1)
			}
		}
	}
	return p
}

// early is p without what a memory holder accepted of its last slot after the result: the next
// start then finds it behind the cut. (A granted nothing more before it had that of a slot.)
func early(t *testing.T, in origintxn.RecoverInput, p origintxn.Prefix) (out origintxn.Prefix, left int) {
	t.Helper()
	out = p
	out.Sources = slices.Clone(p.Sources)
	for i, s := range out.Sources {
		at := map[uint64]record.NormalRef{}
		accepted := map[uint64]bool{}
		for _, j := range in.Journals {
			for _, raw := range j.Frames {
				if ref, err := record.NormalReference(raw); err != nil {
					t.Fatal(err)
				} else if ref.Stream == s.Stream {
					f, err := record.DecodeNormal(raw)
					if err != nil {
						t.Fatal(err)
					}
					a, ok := f.Payload.(record.MemoryAcceptance)
					at[ref.Sequence], accepted[ref.Sequence] = ref, ok && a.Phase == 3 && a.Slot.Serial == p.Cut.Slot.Serial
				}
			}
		}
		for ; s.Through > 0 && accepted[s.Through]; s.Through-- {
			left++
		}
		s.Last = nil
		if ref, ok := at[s.Through]; ok {
			s.Last = &ref
		}
		out.Sources[i] = s
	}
	return out, left
}

// viewBehind is the view of the authority at p, with nothing below the start s. v is all of it.
func viewBehind(v closure.View, p origintxn.Prefix) closure.View {
	v.Cut, v.Streams = p.Cut, slices.Clone(v.Streams)
	for i, s := range v.Streams {
		x := p.Sources[slices.IndexFunc(p.Sources, func(x record.SourceCut) bool { return x.Stream == s.Stream })]
		v.Streams[i].Anchor, v.Streams[i].Frames = x.Anchor, s.Frames[x.Anchor-1:x.Through]
	}
	return v
}

// nextStart is the start at p that is made from what is left behind the start s in the same authority.
func (w *crashWorld) nextStart(view closure.View, running origintxn.RecoverInput, p origintxn.Prefix, s *origintxn.Start) (*origintxn.Start, record.MixedChain, error) {
	w.t.Helper()
	p = from(p, s)
	r, err := origintxn.RecoverPrefix(behindIt(w.t, running, s), p)
	if err != nil {
		return nil, record.MixedChain{}, err
	}
	facts, err := r.StartFacts(p.Cut, startImages)
	if err != nil {
		return nil, facts, err
	}
	meta := mixedMeta()
	meta.Start = &s.Checkpoint
	c, err := closure.CaptureMixed(viewBehind(view, p), meta, facts)
	if err != nil {
		return nil, facts, fmt.Errorf("the capture: %w", err)
	}
	raw, err := record.EncodeMixedClosureCheckpoint(c)
	if err != nil {
		return nil, facts, err
	}
	if c, err = record.DecodeMixedClosureCheckpoint(raw); err != nil {
		return nil, facts, err
	}
	next, err := r.StartInside(c)
	return next, facts, err
}

// sameFacts reports whether the start s says facts, to the byte.
func sameFacts(t *testing.T, s *origintxn.Start, facts record.MixedChain) bool {
	t.Helper()
	d, err := record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: s.Checkpoint.Manifest, Mixed: facts})
	if err != nil {
		t.Fatal(err)
	}
	return d == s.Digest
}

// otherStart captures at p behind the start s with each thing changed that the frames behind it
// name below it. The capture refuses that by the typed graph, though the frames are all there.
func (w *crashWorld) otherStart(view closure.View, p origintxn.Prefix, s *origintxn.Start, facts record.MixedChain, seen map[string]int) {
	w.t.Helper()
	below := func(ref record.NormalRef) bool {
		return slices.ContainsFunc(s.Checkpoint.Manifest.Sources, func(x record.SourceCut) bool { return x.Stream == ref.Stream && ref.Sequence <= x.Through })
	}
	v := viewBehind(view, p)
	edits := map[string]func(*record.MixedClosureCheckpoint){
		"its own slot": func(c *record.MixedClosureCheckpoint) {
			c.Manifest.Cut.Certificate.SHA256[0] ^= 1
			c.Mixed.Place = c.Manifest.Cut
		},
	}
	for _, stream := range v.Streams {
		for _, raw := range stream.Frames {
			f, err := record.DecodeNormal(raw)
			if ref, _ := record.NormalReference(raw); err != nil || below(ref) {
				continue
			}
			sessions := func(edit func(*record.MixedSession)) func(*record.MixedClosureCheckpoint) {
				return func(c *record.MixedClosureCheckpoint) {
					m := &c.Mixed
					m.Sessions = slices.Clone(m.Sessions)
					for i := range m.Sessions {
						m.Sessions[i].Floors = slices.Clone(m.Sessions[i].Floors)
						edit(&m.Sessions[i])
					}
				}
			}
			switch x := f.Payload.(type) {
			case record.TxnClaim:
				if below(x.Session) {
					edits["the session of a claim"] = sessions(func(s *record.MixedSession) { s.Nonce[0] ^= 1 })
				}
			case record.TxnBind:
				if below(x.Affinity) {
					edits["the affinity of a bind"] = func(c *record.MixedClosureCheckpoint) { c.Mixed.Affinity = nil }
				}
			case record.TxnFloor:
				if below(x.Previous) && x.PreviousFloor > 0 {
					edits["the floor before a floor"] = sessions(func(s *record.MixedSession) { s.Floors = nil })
				}
			case record.TxnSession:
				if x.Previous != nil && below(*x.Previous) {
					edits["the floor before a close"] = sessions(func(s *record.MixedSession) { s.Nonce[0] ^= 1 })
				}
			}
		}
	}
	for name, edit := range edits {
		if seen[name] > 5 {
			continue
		}
		meta, c := mixedMeta(), s.Checkpoint
		edit(&c)
		meta.Start = &c
		_, err := closure.CaptureMixed(v, meta, facts)
		var refusal *closure.Refusal
		if !errors.As(err, &refusal) || refusal.Rule != closure.RuleDecisions || !strings.Contains(err.Error(), "typed graph") {
			w.t.Fatalf("behind a start with %s changed: %v", name, err)
		}
		seen[name]++
	}
}

// The next checkpoint in the same authority: from a start inside of it, and nothing left below,
// each later place gives the facts that it gives from the baseline, to the byte. Its manifest has
// the slots after the start alone and names it, and a recovery from the end of a long chain of
// such starts has the history of the full replay.
func TestTheNextStartInsideTheSameAuthority(t *testing.T) {
	made, chained, longest, later := 0, 0, 0, 0
	refused, tampered := map[string]int{}, map[string]int{}
	for seed := uint64(0); seed < 4; seed += uint64(shortStride(2)) { //nolint:gosec // small
		review6aHistory(t, seed, 3, func(w *crashWorld, in origintxn.RecoverInput) {
			full, err := origintxn.Recover(in)
			if err != nil {
				t.Fatal(err)
			}
			if testing.Short() && len(in.Predecessors) < 3 {
				return // the longest history has the others in it
			}
			for at := range in.Predecessors {
				running := runningEvidence(t, in, at)
				view := w.view(running.Successor, record.SelectedRef{})
				var starts []*origintxn.Start // each made from the baseline
				var chain *origintxn.Start    // each made from the one before
				links := 0
				for k, kinds := uint64(1), review5fKinds(t, in, at); kinds[k] != 0; k++ {
					p, ok := review6aPlace(t, in, at, k)
					if !ok || testing.Short() && k%3 != 0 {
						continue
					}
					if at%2 == 0 {
						var left int
						p, left = early(t, running, p)
						later += left
					}
					name := fmt.Sprintf("seed %d, authority %d, slot %d", seed, at, k)
					s, _, whole := w.startInside(running, p)
					for i, old := range append(slices.Clone(starts), chain) {
						if old == nil || i < len(starts) && (i+int(k))%11 != 0 { //nolint:gosec // small
							continue
						}
						next, facts, err := w.nextStart(view, running, p, old)
						if whole != nil && strings.Contains(whole.Error(), "prefix") || err != nil && !strings.Contains(err.Error(), "the capture") {
							if whole == nil || err == nil {
								t.Fatalf("%s from slot %d: %v, from the baseline: %v", name, old.Checkpoint.Mixed.Place.Slot.Serial, err, whole)
							}
							continue
						}
						if err != nil {
							refused[err.Error()]++
							continue
						}
						m := next.Checkpoint.Manifest
						if s != nil && !sameFacts(t, s, facts) || m.Predecessor == nil || *m.Predecessor != old.Digest || uint64(len(m.Slots)) != k-old.Checkpoint.Mixed.Place.Slot.Serial {
							t.Fatalf("%s from slot %d: other facts or another manifest than from the baseline", name, old.Checkpoint.Mixed.Place.Slot.Serial)
						}
						made++
						w.otherStart(view, from(p, old), old, facts, tampered)
						if i < len(starts) {
							continue
						}
						chain, links = next, links+1
						got, err := origintxn.Recover(w.trimmedTo(in, at, next))
						if err != nil {
							t.Fatalf("%s, %d starts in a row: %v", name, links+1, err)
						}
						sameStart(t, name, next, got, full, false)
						chained++
					}
					if s != nil {
						starts = append(starts, s)
						if chain == nil {
							chain = s
						}
					}
				}
				longest = max(longest, links)
			}
		})
	}
	t.Logf("%d starts from a start, %d recoveries from a chain, the longest of %d; %d acceptances behind a cut; captures refused: %v; refused behind a changed start: %v", made, chained, longest, later, refused, tampered)
	if made == 0 || longest < 5 || later == 0 || len(refused) > 0 || len(tampered) < 4 || !testing.Short() && len(tampered) < 5 {
		t.Fatal("the histories do not show what the test is for, or a capture was refused")
	}
}

// What does not go on from the start that it is said to go on from is refused, each by its name.
func TestRefusedNextStartsInsideTheSameAuthority(t *testing.T) {
	insideWorld(t, func(w *crashWorld, in origintxn.RecoverInput, _ *origintxn.Recovered) {
		_, start := w.middle(in, 0)
		k := start.Checkpoint.Mixed.Place.Slot.Serial
		running := runningEvidence(t, in, 0)
		view := w.view(running.Successor, record.SelectedRef{})
		var p origintxn.Prefix
		var next *origintxn.Start
		for n := k + 1; next == nil; n++ {
			if review5fKinds(t, in, 0)[n] == 0 {
				t.Fatal("no later place")
			}
			q, ok := review6aPlace(t, in, 0, n)
			if !ok {
				continue
			}
			var err error
			if next, _, err = w.nextStart(view, running, q, start); err != nil && !errors.Is(err, origintxn.ErrUnsupported) {
				t.Fatalf("slot %d: %v", n, err)
			}
			p = q
		}
		q := from(p, start)
		trimmed := behindIt(t, running, start)
		stream := slices.IndexFunc(q.Sources, func(s record.SourceCut) bool { return s.Anchor > 1 })
		for name, c := range map[string]struct {
			want error
			says string
			edit func(in *origintxn.RecoverInput, p *origintxn.Prefix)
		}{
			"the start's own place": {origintxn.ErrContradiction, "behind a start at slot", func(_ *origintxn.RecoverInput, p *origintxn.Prefix) { p.Cut = start.Checkpoint.Mixed.Place }},
			"streams from the first frame": {origintxn.ErrContradiction, "or from the cut of the start", func(_ *origintxn.RecoverInput, p *origintxn.Prefix) {
				p.Sources[stream].Anchor = 1
			}},
			"a stream of the start left out": {origintxn.ErrContradiction, "not up to the cut of its start", func(_ *origintxn.RecoverInput, p *origintxn.Prefix) {
				p.Sources = slices.Delete(p.Sources, stream, stream+1)
			}},
			"the frame at a cut is gone": {origintxn.ErrWaiting, "", func(in *origintxn.RecoverInput, p *origintxn.Prefix) {
				in.Journals = slices.Clone(in.Journals)
				for i, j := range in.Journals {
					in.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
						ref, _ := record.NormalReference(raw)
						return ref.Stream == p.Sources[stream].Stream && ref.Sequence == p.Sources[stream].Anchor
					})
				}
			}},
			"another digest": {origintxn.ErrContradiction, "not the checkpoint that was proven", func(in *origintxn.RecoverInput, _ *origintxn.Prefix) {
				in.Start = &origintxn.Start{Checkpoint: start.Checkpoint, Digest: record.Hash{1}}
			}},
			"a copy of the authority that runs": {origintxn.ErrContradiction, "still runs", func(in *origintxn.RecoverInput, p *origintxn.Prefix) {
				in.Equivalents = []origintxn.Equivalent{{Authority: p.Cut.Slot.Authority}}
			}},
		} {
			bad, place := trimmed, q
			place.Sources = slices.Clone(q.Sources)
			c.edit(&bad, &place)
			if _, err := origintxn.RecoverPrefix(bad, place); !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s: %v", name, err)
			}
		}

		r, err := origintxn.RecoverPrefix(trimmed, q)
		if err != nil {
			t.Fatal(err)
		}
		for name, edit := range map[string]func(*record.ClosureCheckpoint){
			"no predecessor":      func(m *record.ClosureCheckpoint) { m.Predecessor = nil },
			"another predecessor": func(m *record.ClosureCheckpoint) { m.Predecessor = &record.Hash{1} },
		} {
			bad := next.Checkpoint
			edit(&bad.Manifest)
			if _, err := r.StartInside(bad); !errors.Is(err, origintxn.ErrContradiction) || !strings.Contains(err.Error(), "another start") {
				t.Errorf("%s: %v", name, err)
			}
		}
		whole, err := origintxn.RecoverPrefix(running, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := whole.StartInside(next.Checkpoint); !errors.Is(err, origintxn.ErrContradiction) {
			t.Errorf("proven by a prefix from the baseline: %v", err)
		}

		facts, err := r.StartFacts(q.Cut, startImages)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string]struct {
			rule closure.Rule
			edit func(*closure.View, *closure.Meta, *record.MixedChain)
		}{
			"a stream from another frame": {closure.RuleSources, func(v *closure.View, _ *closure.Meta, _ *record.MixedChain) {
				i := slices.IndexFunc(v.Streams, func(s closure.Stream) bool { return s.Anchor > 1 && len(s.Frames) > 1 })
				v.Streams[i].Anchor++
				v.Streams[i].Frames = v.Streams[i].Frames[1:]
			}},
			"a stream of the start left out": {closure.RuleSources, func(v *closure.View, _ *closure.Meta, _ *record.MixedChain) {
				i := slices.IndexFunc(v.Streams, func(s closure.Stream) bool { return s.Anchor > 1 && len(s.Frames) == 1 })
				if i < 0 {
					t.Fatal("every stream went on")
				}
				v.Streams = slices.Delete(v.Streams, i, i+1)
			}},
			"facts of no start inside": {closure.RuleDecisions, func(_ *closure.View, _ *closure.Meta, m *record.MixedChain) { m.Version, m.Inside = 2, nil }},
			"another frame at a cut of the start": {closure.RuleSources, func(_ *closure.View, m *closure.Meta, _ *record.MixedChain) {
				c := *m.Start
				c.Manifest.Sources = slices.Clone(c.Manifest.Sources)
				for i, s := range c.Manifest.Sources {
					if s.Last != nil {
						last := *s.Last
						last.SHA256[0] ^= 1
						c.Manifest.Sources[i].Last = &last
						break
					}
				}
				m.Start = &c
			}},
			"the place of the start itself": {closure.RuleSlots, func(v *closure.View, m *closure.Meta, _ *record.MixedChain) {
				*v, m.Start = viewBehind(view, from(p, next)), &next.Checkpoint
			}},
			"a start at the end of an authority": {closure.RuleSlots, func(_ *closure.View, m *closure.Meta, _ *record.MixedChain) {
				c := *m.Start
				c.Mixed.Version, c.Mixed.Inside = 2, nil
				m.Start = &c
			}},
			"a start and another predecessor": {closure.RuleSlots, func(_ *closure.View, m *closure.Meta, _ *record.MixedChain) {
				m.Predecessor = &start.Checkpoint.Manifest
			}},
			"without the start": {"", func(_ *closure.View, m *closure.Meta, _ *record.MixedChain) { m.Start = nil }},
		} {
			v, meta, facts := viewBehind(view, q), mixedMeta(), facts
			meta.Start = &start.Checkpoint
			c.edit(&v, &meta, &facts)
			_, err := closure.CaptureMixed(v, meta, facts)
			var refusal *closure.Refusal
			if err == nil || c.rule != "" && (!errors.As(err, &refusal) || refusal.Rule != c.rule) {
				t.Errorf("the capture, %s: %v", name, err)
			}
		}

		// The typed graph by itself: with a frame of below the start, and behind what is no such start.
		frames, err := viewBehind(view, q).Frames()
		if err != nil {
			t.Fatal(err)
		}
		typed := record.NormalRecovery{Authority: running.Successor, IssuedThrough: q.Cut.Slot.Serial, Selected: &q.Cut}
		for ref, raw := range frames {
			deps, err := record.NormalFrameDependencies(raw)
			if err != nil {
				t.Fatal(err)
			}
			typed.Graph = append(typed.Graph, record.RecoveryNode{Frame: ref, Dependencies: deps})
		}
		if err := record.VerifyJournalTxnGraphBehind(typed, frames, start.Checkpoint); err == nil || !strings.Contains(err.Error(), "a frame below its start") {
			t.Errorf("a graph with the frames at the cuts: %v", err)
		}
		for name, edit := range map[string]func(*record.MixedClosureCheckpoint){
			"of another authority":  func(c *record.MixedClosureCheckpoint) { c.Manifest.Authority[0] ^= 1 },
			"of version 2":          func(c *record.MixedClosureCheckpoint) { c.Mixed.Version = 2 },
			"without its inside":    func(c *record.MixedClosureCheckpoint) { c.Mixed.Inside = nil },
			"at another place":      func(c *record.MixedClosureCheckpoint) { c.Mixed.Place.Slot.Serial++ },
			"with something open":   func(c *record.MixedClosureCheckpoint) { c.Mixed.Open = []record.MixedOpen{{}} },
			"of an unknown session": func(c *record.MixedClosureCheckpoint) { c.Mixed.Sessions = nil },
			"without its table":     func(c *record.MixedClosureCheckpoint) { c.Mixed.Identities = nil },
		} {
			c := start.Checkpoint
			edit(&c)
			if err := record.VerifyJournalTxnGraphBehind(record.NormalRecovery{Authority: running.Successor}, nil, c); err == nil || !strings.Contains(err.Error(), "graph behind a ") {
				t.Errorf("a graph behind a start %s: %v", name, err)
			}
		}
	})
}
