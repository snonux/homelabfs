package sequencer_test

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// startInside makes the start at place p of authority at from what the authority had while it
// ran, as it comes back from the disk.
func (w *crashWorld) startInside(running origintxn.RecoverInput, p origintxn.Prefix) (*origintxn.Start, *origintxn.Recovered, error) {
	w.t.Helper()
	r, err := origintxn.RecoverPrefix(running, p)
	if err != nil {
		return nil, nil, err
	}
	facts, err := r.StartFacts(p.Cut, startImages)
	if err != nil {
		w.t.Fatal(err)
	}
	v := w.view(running.Successor, p.Cut)
	for i, s := range v.Streams {
		n := slices.IndexFunc(p.Sources, func(x record.SourceCut) bool { return x.Stream == s.Stream })
		v.Streams[i].Frames = s.Frames[:p.Sources[n].Through]
	}
	c, err := closure.CaptureMixed(v, mixedMeta(), facts)
	if err != nil {
		return nil, nil, err
	}
	raw, err := record.EncodeMixedClosureCheckpoint(c)
	if err != nil {
		w.t.Fatal(err)
	}
	if c, err = record.DecodeMixedClosureCheckpoint(raw); err != nil {
		w.t.Fatal(err)
	}
	s, err := r.StartInside(c)
	if err != nil {
		w.t.Fatal(err)
	}
	return s, r, nil
}

// trimmedTo is in with the start s inside predecessor at, and with nothing of what lies below:
// no authority before it, and of its own streams no frame up to the source cuts.
func (w *crashWorld) trimmedTo(in origintxn.RecoverInput, at int, s *origintxn.Start) origintxn.RecoverInput {
	w.t.Helper()
	if at > 0 {
		in = w.startedAt(in, at-1, s)
	}
	in.Start, in.Baseline = s, record.Hash{0xee}
	cuts := map[record.OriginStream]uint64{}
	for _, x := range s.Checkpoint.Manifest.Sources {
		cuts[x.Stream] = x.Through
	}
	rest := func(frames [][]byte) [][]byte {
		return slices.DeleteFunc(slices.Clone(frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			return ref.Sequence <= cuts[ref.Stream]
		})
	}
	in.Journals, in.Equivalents, in.Witnesses = slices.Clone(in.Journals), slices.Clone(in.Equivalents), slices.Clone(in.Witnesses)
	for i := range in.Journals {
		in.Journals[i].Frames = rest(in.Journals[i].Frames)
	}
	for i := range in.Equivalents {
		in.Equivalents[i].Frames = rest(in.Equivalents[i].Frames)
	}
	for i := range in.Witnesses {
		x := &in.Witnesses[i]
		x.Ledger, x.Disk.Ends = rest(x.Ledger), slices.Clone(x.Disk.Ends)
		for k, e := range x.Disk.Ends {
			e.Frames = maps.Clone(e.Frames)
			maps.DeleteFunc(e.Frames, func(n uint64, _ record.NormalRef) bool { return n <= cuts[e.Stream] })
			e.First = max(e.First, cuts[e.Stream]+1)
			x.Disk.Ends[k] = e
		}
	}
	return in
}

// sameStart holds a recovery from a start inside an authority against the full replay, down to
// the bytes of the next start. If the full replay had less evidence than the start was made from,
// the start may know of more unchosen grants and of more nodes.
func sameStart(t *testing.T, name string, s *origintxn.Start, got, full *origintxn.Recovered, less bool) {
	t.Helper()
	sameHistory(t, name, s, got, full)
	// Of the start's authority and the later ones the same is kept, as much of it as there is.
	kept := func(r *origintxn.Recovered) (out []string) {
		for _, e := range r.Volatile() {
			switch {
			case slices.ContainsFunc(s.Checkpoint.Mixed.Start.Alive, func(a record.MixedAlive) bool { return a.Authority == e.Authority }) && e.Authority != s.Checkpoint.Manifest.Authority:
			case e.EndsAt == nil:
				out = append(out, fmt.Sprintf("%x %x copy", e.Authority[:4], e.Missing))
			default:
				out = append(out, fmt.Sprintf("%x %x %d", e.Authority[:4], e.Missing, *e.EndsAt))
			}
		}
		slices.Sort(out)
		return out
	}
	if a, b := kept(got), kept(full); !slices.Equal(a, b) {
		t.Fatalf("%s: keeps %v, the full replay %v", name, a, b)
	}
	next := record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}}
	a, errA := got.StartFacts(next, startImages)
	b, errB := full.StartFacts(next, startImages)
	if less && errA == nil && errB == nil {
		for i := range b.Highest {
			if len(a.Highest) != len(b.Highest) || a.Highest[i].Authority != b.Highest[i].Authority || a.Highest[i].Serial < b.Highest[i].Serial {
				t.Fatalf("%s: highest serials %v, the full replay has %v", name, a.Highest, b.Highest)
			}
		}
		for i, x := range b.Start.Alive {
			for _, n := range x.Nodes {
				if !slices.Contains(a.Start.Alive[i].Nodes, n) {
					t.Fatalf("%s: node %x is not alive", name, n)
				}
			}
		}
		a.Highest, a.Start.Alive = b.Highest, b.Start.Alive
	}
	if (errA == nil) != (errB == nil) || !reflect.DeepEqual(a, b) {
		t.Fatalf("%s: another next start:\n%+v %v\n%+v %v", name, a, errA, b, errB)
	}
}

// Slice 6b of r15. For every slot of histories with everything in them: a recovery that begins
// there, inside the authority, with nothing left of what lies below, reads what the full replay
// reads. So it does if the authority died right there, and if all below is there still.
func TestAStartInsideAnAuthorityReadsTheHistoryOfTheFullReplay(t *testing.T) {
	began, last, floors, copies := 0, 0, 0, 0
	for seed := uint64(0); seed < 3; seed += uint64(shortStride(2)) { //nolint:gosec // small
		review6aHistory(t, seed, 3, func(w *crashWorld, in origintxn.RecoverInput) {
			full, err := origintxn.Recover(in)
			if err != nil {
				t.Fatal(err)
			}
			if len(in.Equivalents) > 0 {
				copies++
			}
			for at := range in.Predecessors {
				kinds := review5fKinds(t, in, at)
				for k := uint64(1); kinds[k] != 0; k++ {
					p, ok := review6aPlace(t, in, at, k)
					if !ok {
						continue
					}
					s, prefix, err := w.startInside(runningEvidence(t, in, at), p)
					if err != nil {
						continue // TestReview6aEverySlot says which
					}
					name := fmt.Sprintf("seed %d, authority %d, slot %d of %d", seed, at, k, len(kinds))
					sameHistory(t, name+", the prefix", s, prefix, prefix)
					whole := in
					whole.Start = s
					died := review6aDied(t, w, in, at, p)
					there, err := origintxn.Recover(died)
					if err != nil {
						t.Fatalf("%s, died there: %v", name, err)
					}
					for what, x := range map[string]struct {
						in   origintxn.RecoverInput
						want *origintxn.Recovered
					}{
						"trimmed": {w.trimmedTo(in, at, s), full}, "all below there": {whole, full}, "died there": {w.trimmedTo(died, at, s), there},
					} {
						got, err := origintxn.Recover(x.in)
						if err != nil {
							t.Fatalf("%s, %s: %v", name, what, err)
						}
						sameStart(t, name+", "+what, s, got, x.want, false)
					}
					began++
					if at == len(in.Predecessors)-1 {
						last++
					}
					if len(s.Checkpoint.Mixed.Inside.Opened) > 0 && kinds[k+1] == record.TxnFloorKind {
						floors++
					}
				}
			}
		})
	}
	t.Logf("%d starts, %d of them in the last authority, %d right before a floor of a session opened below, %d histories with copies", began, last, floors, copies)
	if began == 0 || last == 0 || !testing.Short() && floors == 0 {
		t.Fatal("the histories do not show what the test is for")
	}
}

// insideWorld is a history of two authorities with writes and transactions, the evidence of a
// recovery behind the second, and a place in the middle of the first.
func insideWorld(t *testing.T, see func(w *crashWorld, in origintxn.RecoverInput, full *origintxn.Recovered)) {
	t.Helper()
	w := review5fWorld(t, review5fFirst)
	w.write(w.nodes[inO2])
	w.settle()
	w.rename(w.nodes[inO1], 2)
	w.settle()
	w.write(w.nodes[inO2])
	w.settle()
	w.review5fEnds(inC, nil)
	w.settle()
	w.write(w.nodes[inO2])
	w.settle()
	w.review5fEnds(inA, func(in origintxn.RecoverInput, full *origintxn.Recovered) { see(w, in, full) })
}

// middle is a place of authority at in the middle, with its start.
func (w *crashWorld) middle(in origintxn.RecoverInput, at int) (origintxn.Prefix, *origintxn.Start) {
	w.t.Helper()
	for k := uint64(len(review5fKinds(w.t, in, at)) / 2); k > 0; k-- { //nolint:gosec // small
		p, ok := review6aPlace(w.t, in, at, k)
		if !ok {
			continue
		}
		if s, _, err := w.startInside(runningEvidence(w.t, in, at), p); err == nil {
			return p, s
		}
	}
	w.t.Fatal("no place in the middle")
	return origintxn.Prefix{}, nil
}

// What does not fit a start inside an authority is refused, each by its name.
func TestRefusedStartsInsideAnAuthority(t *testing.T) {
	insideWorld(t, func(w *crashWorld, in origintxn.RecoverInput, full *origintxn.Recovered) {
		p, start := w.middle(in, 0)
		k, a := p.Cut.Slot.Serial, in.Predecessors[0]
		good := w.trimmedTo(in, 0, start)
		got, err := origintxn.Recover(good)
		if err != nil {
			t.Fatal(err)
		}
		sameStart(t, "the good one", start, got, full, false)
		changed := func(edit func(*record.MixedClosureCheckpoint)) *origintxn.Start {
			raw, err := record.EncodeMixedClosureCheckpoint(start.Checkpoint)
			if err != nil {
				t.Fatal(err)
			}
			c, err := record.DecodeMixedClosureCheckpoint(raw)
			if err != nil {
				t.Fatal(err)
			}
			edit(&c)
			d, err := record.MixedClosureCheckpointDigest(c)
			if err != nil {
				t.Fatal(err)
			}
			return &origintxn.Start{Checkpoint: c, Digest: d}
		}
		// The frame of a node at or below the cut that keep takes, once more behind all others.
		again := func(in *origintxn.RecoverInput, keep func(any) bool) {
			for i, j := range w.sealedJournals(in) {
				for _, raw := range j {
					f, err := record.DecodeNormal(raw)
					if err != nil {
						t.Fatal(err)
					}
					ref, _ := record.NormalReference(raw)
					cut := slices.IndexFunc(p.Sources, func(s record.SourceCut) bool { return s.Stream == ref.Stream })
					if cut < 0 || ref.Sequence > p.Sources[cut].Through || !keep(f.Payload) {
						continue
					}
					end := p.Sources[cut].Through
					for _, raw := range in.Journals[i].Frames {
						if r, _ := record.NormalReference(raw); r.Stream == ref.Stream {
							end = max(end, r.Sequence)
						}
					}
					_, more := w.f.encode(ref.Stream, ref.Creator, end+1, f.Operation, f.Payload)
					in.Journals[i].Frames = append(slices.Clone(in.Journals[i].Frames), more)
					in.Witnesses = slices.Clone(in.Witnesses)
					for n, x := range in.Witnesses {
						if x.Disk.Node == ref.Stream.Origin && x.Authority == p.Cut.Slot.Authority {
							in.Witnesses[n] = w.withFrame(x, more)
						}
					}
					return
				}
			}
			t.Fatal("no such frame below the place")
		}
		disk := func(in *origintxn.RecoverInput, edit func(*selection.End)) {
			in.Witnesses = slices.Clone(in.Witnesses)
			for i, x := range in.Witnesses {
				if x.Authority != p.Cut.Slot.Authority || x.Disk.Node != a.Sequencer.Node {
					continue
				}
				x.Disk.Ends = slices.Clone(x.Disk.Ends)
				for n := range x.Disk.Ends {
					x.Disk.Ends[n].Frames = maps.Clone(x.Disk.Ends[n].Frames)
					edit(&x.Disk.Ends[n])
				}
				in.Witnesses[i] = x
			}
		}
		cut := func(s record.OriginStream) record.SourceCut {
			return p.Sources[slices.IndexFunc(p.Sources, func(x record.SourceCut) bool { return x.Stream == s })]
		}
		for name, c := range map[string]struct {
			want error
			says string
			edit func(*origintxn.RecoverInput)
		}{
			"another digest": {origintxn.ErrContradiction, "not the checkpoint that was proven", func(in *origintxn.RecoverInput) {
				in.Start = &origintxn.Start{Checkpoint: start.Checkpoint, Digest: record.Hash{1}}
			}},
			"another history that the authority began from": {origintxn.ErrContradiction, "rests on another history", func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) { c.Mixed.Inside.Baseline[0] ^= 1 })
			}},
			"another history at the place": {origintxn.ErrContradiction, "rests on another history", func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) { c.Mixed.History[0] ^= 1 })
			}},
			"a slot behind it in its sources": {origintxn.ErrContradiction, "take in a slot behind it", func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) { c.Manifest.IssuedThrough++ })
			}},
			"the certificate of another slot": {origintxn.ErrContradiction, "does not rest on the slot that the start is at", func(in *origintxn.RecoverInput) {
				in.Start = changed(func(c *record.MixedClosureCheckpoint) {
					c.Mixed.Place.Certificate.SHA256[0] ^= 1
					c.Manifest.Cut.Certificate.SHA256[0] ^= 1
				})
			}},
			"a result once more behind the cut": {origintxn.ErrContradiction, "behind the start", func(in *origintxn.RecoverInput) {
				again(in, func(p any) bool { _, ok := p.(record.NormalResult); return ok })
			}},
			"a choice once more behind the cut": {origintxn.ErrContradiction, "behind the start", func(in *origintxn.RecoverInput) {
				again(in, func(p any) bool { _, ok := p.(record.OriginChoice); return ok })
			}},
			"an acceptance once more behind the cut": {nil, "", func(in *origintxn.RecoverInput) {
				again(in, func(p any) bool { _, ok := p.(record.MemoryAcceptance); return ok })
			}},
			"a grant once more behind the cut": {origintxn.ErrContradiction, "other side of the start's source cut", func(in *origintxn.RecoverInput) {
				again(in, func(p any) bool { _, ok := p.(record.NormalGrant); return ok })
			}},
			"a certificate once more behind the cut": {origintxn.ErrContradiction, "a second certificate", func(in *origintxn.RecoverInput) {
				again(in, func(p any) bool { _, ok := p.(record.SlotSelection); return ok })
			}},
			"a disk that ends below the cut": {origintxn.ErrWaiting, "older state", func(in *origintxn.RecoverInput) {
				disk(in, func(e *selection.End) { e.Through, e.Frames = cut(e.Stream).Through-1, nil })
			}},
			"a disk with another frame at the cut": {origintxn.ErrContradiction, "another frame", func(in *origintxn.RecoverInput) {
				disk(in, func(e *selection.End) {
					ref := *cut(e.Stream).Last
					ref.SHA256[0] ^= 1
					e.Frames[ref.Sequence] = ref
				})
			}},
			"a journal with another frame at the cut": {origintxn.ErrContradiction, "another frame", func(in *origintxn.RecoverInput) {
				s := p.Sources[slices.IndexFunc(p.Sources, func(s record.SourceCut) bool { return s.Last != nil })]
				var raw []byte
				for _, frames := range w.sealedJournals(in) {
					for _, x := range frames {
						if ref, _ := record.NormalReference(x); ref == *s.Last {
							f, err := record.DecodeNormal(x)
							if err != nil {
								t.Fatal(err)
							}
							_, raw = w.f.encode(ref.Stream, ref.Creator, ref.Sequence, uid(0x99), f.Payload)
						}
					}
				}
				for i, j := range in.Journals {
					if j.Node == s.Stream.Origin {
						in.Journals[i].Frames = slices.Insert(slices.Clone(j.Frames), 0, raw)
					}
				}
			}},
			"a hole right behind the cut": {origintxn.ErrWaiting, "", func(in *origintxn.RecoverInput) {
				for i, j := range in.Journals {
					in.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
						s, ok := review5fSlot(t, raw)
						return ok && s.Authority == p.Cut.Slot.Authority && s.Serial == k+1
					})
				}
			}},
			"a checkpoint of the same authority": {origintxn.ErrUnsupported, "at or below the start", func(in *origintxn.RecoverInput) {
				c := start.Checkpoint
				c.Mixed.Version, c.Mixed.Inside = 2, nil
				in.Checkpoint = &c
			}},
			"its own checkpoint to prove": {origintxn.ErrUnsupported, "by the prefix that it is made from", func(in *origintxn.RecoverInput) { in.Checkpoint = &start.Checkpoint }},
		} {
			in := good
			in.Journals = slices.Clone(good.Journals)
			c.edit(&in)
			got, err := origintxn.Recover(in)
			if !errors.Is(err, c.want) || err != nil && !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s: %v", name, err)
			}
			if c.want == nil && err == nil {
				sameHistory(t, name, start, got, full)
			}
		}
		// A place further on in the same authority reads each stream from the start's cut on, and so
		// it must say (TestRefusedNextStartsInsideTheSameAuthority has the other refusals).
		running := runningEvidence(t, in, 0)
		running.Start = start
		q, _ := review6aPlace(t, in, 0, k+1)
		if _, err := origintxn.RecoverPrefix(running, q); !errors.Is(err, origintxn.ErrContradiction) || !strings.Contains(err.Error(), "from the cut of the start") {
			t.Errorf("a prefix of the authority that the start is inside of, from the first frames: %v", err)
		}
	})
}

// sealedJournals are the frames of each journal of in as the nodes' disks have them.
func (w *crashWorld) sealedJournals(in *origintxn.RecoverInput) map[int][][]byte {
	out := map[int][][]byte{}
	for i, j := range in.Journals {
		frames, err := w.nodes[slices.IndexFunc(w.nodes[:], func(n *crashNode) bool { return n.launch.Node == j.Node })].frames()
		if err != nil {
			w.t.Fatal(err)
		}
		out[i] = frames
	}
	return out
}

// withFrame is x with one more frame at the end of its journal.
func (w *crashWorld) withFrame(x origintxn.Witness, raw []byte) origintxn.Witness {
	ref, err := record.NormalReference(raw)
	if err != nil {
		w.t.Fatal(err)
	}
	x.Disk.Ends = slices.Clone(x.Disk.Ends)
	for i, e := range x.Disk.Ends {
		if e.Stream == ref.Stream {
			e.Through, e.Frames = ref.Sequence, maps.Clone(e.Frames)
			e.Frames[ref.Sequence] = ref
			x.Disk.Ends[i] = e
			if ref.Kind == record.NormalGrantKind {
				x.Ledger = append(slices.Clone(x.Ledger), raw)
			}
		}
	}
	return x
}

// copied is in with the copies of these nodes' frames that their memory holders sealed, for each
// authority, and without the nodes' own disks. If bare, without their journals too.
func (w *crashWorld) copied(in origintxn.RecoverInput, bare bool, nodes ...record.UUID) origintxn.RecoverInput {
	w.t.Helper()
	in.Equivalents = slices.Clone(in.Equivalents)
	for _, a := range in.Predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, j := range in.Journals {
			if !slices.Contains(nodes, j.Node) || slices.ContainsFunc(in.Equivalents, func(e origintxn.Equivalent) bool { return e.Authority == hash && e.Missing == j.Node }) {
				continue
			}
			e := origintxn.Equivalent{Authority: hash, Holder: a.Sequencer, Missing: j.Node}
			if j.Node == a.Sequencer.Node {
				e.Holder = a.OwnerPartner
			}
			for _, raw := range j.Frames {
				if slot, ok := review5fSlot(w.t, raw); ok && slot.Authority == hash {
					e.Frames = append(e.Frames, raw)
				}
			}
			in.Equivalents = append(in.Equivalents, e)
		}
	}
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(x origintxn.Witness) bool { return slices.Contains(nodes, x.Disk.Node) })
	if bare {
		in.Journals = slices.DeleteFunc(slices.Clone(in.Journals), func(j origintxn.Journal) bool { return slices.Contains(nodes, j.Node) })
	}
	return in
}

// The same with copies in the place of disks: of every node, and of one node whose disk is
// gone while a grant to it that nobody chose is the last one.
func TestAStartInsideAnAuthorityWithCopies(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	w.write(w.nodes[inO2])
	if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
		t.Fatalf("%+v %v", e, err)
	}
	w.review5fEnds(inC, nil)
	w.settle()
	w.write(w.nodes[inO1])
	w.settle()
	w.review5fEnds(inA, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
		all := []record.UUID{}
		for _, j := range in.Journals {
			all = append(all, j.Node)
		}
		starts := 0
		for name, x := range map[string]origintxn.RecoverInput{
			"every node": w.copied(in, false, all...), "one node, its disk gone": w.copied(in, true, w.nodes[inO2].launch.Node),
		} {
			full, err := origintxn.Recover(x)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for at := range in.Predecessors {
				for k := uint64(1); ; k++ {
					p, ok := review6aPlace(t, in, at, k)
					if !ok {
						break
					}
					s, _, err := w.startInside(runningEvidence(t, in, at), p)
					if err != nil {
						continue
					}
					whole := x
					whole.Start = s
					for what, x := range map[string]origintxn.RecoverInput{"trimmed": w.trimmedTo(x, at, s), "all below there": whole} {
						got, err := origintxn.Recover(x)
						if err != nil {
							t.Fatalf("%s, authority %d, slot %d, %s: %v", name, at, k, what, err)
						}
						sameStart(t, fmt.Sprintf("%s, authority %d, slot %d, %s", name, at, k, what), s, got, full, true)
					}
					got, err := origintxn.Recover(whole)
					if err != nil {
						t.Fatal(err)
					}
					for _, e := range full.Volatile() { // the copies for this authority and the later ones, to the byte
						below := slices.ContainsFunc(s.Checkpoint.Mixed.Start.Alive, func(x record.MixedAlive) bool { return x.Authority == e.Authority })
						if e.EndsAt != nil || below && e.Authority != p.Cut.Slot.Authority {
							continue
						}
						if !slices.ContainsFunc(got.Volatile(), func(v origintxn.Equivalent) bool { return reflect.DeepEqual(v, e) }) {
							t.Fatalf("%s, authority %d, slot %d: another copy than the full replay hands on", name, at, k)
						}
					}
					for _, e := range whole.Equivalents { // and those for the authorities before, as they were given
						below := slices.ContainsFunc(s.Checkpoint.Mixed.Start.Alive, func(x record.MixedAlive) bool { return x.Authority == e.Authority })
						if below && e.Authority != p.Cut.Slot.Authority && !slices.ContainsFunc(got.Volatile(), func(v origintxn.Equivalent) bool { return reflect.DeepEqual(v, e) }) {
							t.Fatalf("%s, authority %d, slot %d: a copy of an authority before is not handed on as it was given", name, at, k)
						}
					}
					starts++
				}
			}
		}
		if starts == 0 {
			t.Fatal("no start")
		}
		t.Logf("%d starts", starts)
	})
}

// A start inside an authority is only what the prefix found: the checkpoint's place, sources and
// facts are held against it, and only then there is a digest to write down.
func TestStartInsideHoldsTheCheckpointAgainstThePrefix(t *testing.T) {
	insideWorld(t, func(w *crashWorld, in origintxn.RecoverInput, full *origintxn.Recovered) {
		p, start := w.middle(in, 0)
		r, err := origintxn.RecoverPrefix(runningEvidence(t, in, 0), p)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := r.StartInside(start.Checkpoint); err != nil || s.Digest != start.Digest {
			t.Fatalf("the honest one: %v", err)
		}
		if _, err := full.StartInside(start.Checkpoint); !errors.Is(err, origintxn.ErrUnsupported) {
			t.Errorf("without a prefix: %v", err)
		}
		facts, err := r.StartFacts(p.Cut, startImages)
		if err != nil {
			t.Fatal(err)
		}
		q, _ := review6aPlace(t, in, 0, p.Cut.Slot.Serial+1)
		if _, err := closure.CaptureMixed(w.view(in.Predecessors[0], q.Cut), mixedMeta(), facts); err == nil || !strings.Contains(err.Error(), "another slot than its facts") {
			t.Errorf("a capture at another slot than the facts are of: %v", err)
		}
		for name, edit := range map[string]func(*record.MixedClosureCheckpoint){
			"a version without a place": func(c *record.MixedClosureCheckpoint) { c.Mixed.Version, c.Mixed.Inside = 2, nil },
			"another cut":               func(c *record.MixedClosureCheckpoint) { c.Mixed.Place, c.Manifest.Cut = q.Cut, q.Cut },
			"another source": func(c *record.MixedClosureCheckpoint) {
				c.Manifest.Sources = slices.Clone(c.Manifest.Sources)
				for i, s := range c.Manifest.Sources {
					if last := prefixFrame(t, in, s.Stream, s.Through+1); last != nil {
						c.Manifest.Sources[i].Through, c.Manifest.Sources[i].Last = s.Through+1, last
						return
					}
				}
				t.Fatal("no stream goes on")
			},
			"a source less":               func(c *record.MixedClosureCheckpoint) { c.Manifest.Sources = c.Manifest.Sources[1:] },
			"a later slot in the sources": func(c *record.MixedClosureCheckpoint) { c.Manifest.IssuedThrough++ },
			"another history":             func(c *record.MixedClosureCheckpoint) { c.Mixed.History[0] ^= 1 },
			"another generation": func(c *record.MixedClosureCheckpoint) {
				s := *c.Mixed.Start
				s.Generation++
				c.Mixed.Start = &s
			},
		} {
			c := start.Checkpoint
			edit(&c)
			if _, err := r.StartInside(c); err == nil {
				t.Errorf("%s: taken", name)
			}
		}
	})
}

// A disk of another node than A that lost its end below the cut, with a grant behind it that this
// node may have chosen: without a copy of its journal the recovery waits.
func TestAShortDiskSaysNothingOfWhatLiesBehind(t *testing.T) {
	w := review5fWorld(t, review5fFirst)
	w.write(w.nodes[inO2])
	w.settle()
	w.write(w.nodes[inO2])
	if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
		t.Fatalf("%+v %v", e, err)
	}
	w.review5fEnds(inC, func(in origintxn.RecoverInput, _ *origintxn.Recovered) {
		a, o := in.Predecessors[0], w.nodes[inO2].launch.Node
		in.Gone, in.Equivalents = append(slices.Clone(in.Gone), a.Sequencer, a.OwnerPartner), nil
		var p origintxn.Prefix
		for k := uint64(1); ; k++ {
			q, ok := review6aPlace(t, in, 0, k)
			if !ok {
				break
			}
			p = q
		}
		s, _, err := w.startInside(runningEvidence(t, in, 0), p)
		if err != nil {
			t.Fatal(err)
		}
		in.Start = s
		if _, err := origintxn.Recover(in); err != nil {
			t.Fatalf("with the whole disk the grant has no choice: %v", err)
		}
		disks := review6bRead(in)
		disks.copies = nil
		disks.own[o] = disks.own[o][:len(disks.own[o])-1] // the result below the cut
		if _, err := origintxn.Recover(disks.sealed(t, in)); !errors.Is(err, origintxn.ErrWaiting) {
			t.Errorf("with a short disk: %v", err)
		}
	})
}
