package fsservice

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// slotOf is the serial of the slot that a frame is of, zero for none.
func slotOf(t *testing.T, raw []byte) uint64 {
	t.Helper()
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	switch p := r.Payload.(type) {
	case record.OriginFragment:
		return slotOf(t, p.GrantBytes)
	case record.OriginChoice:
		return p.Slot.Serial
	case record.SlotSelection:
		return p.Slot.Serial
	case record.NormalResult:
		return p.Selected.Slot.Serial
	case record.MemoryAcceptance:
		return p.Slot.Serial
	}
	if g, ok := record.PhaseGrant(r.Payload); ok {
		return g.Slot.Serial
	}
	return 0
}

// placeOf is the prefix of v up to slot k; ok is false if A selected no slot k.
func placeOf(t *testing.T, v closure.View, k uint64) (p origintxn.Prefix, ok bool) {
	t.Helper()
	for _, s := range v.Streams {
		cut := record.SourceCut{Stream: s.Stream, Anchor: 1}
		for _, raw := range s.Frames {
			if slotOf(t, raw) > k {
				break
			}
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			cut.Through, cut.Last = ref.Sequence, &ref
			if r, _ := record.DecodeNormal(raw); r.Payload != nil {
				if c, is := r.Payload.(record.SlotSelection); is && c.Slot.Serial == k {
					p.Cut, ok = record.SelectedRef{Slot: c.Slot, Certificate: ref}, true
				}
			}
		}
		p.Sources = append(p.Sources, cut)
	}
	return p, ok
}

// whileItRan is in, the evidence behind the authority of v, as that authority had it while it ran.
func whileItRan(t *testing.T, in TransactionRecovery, v closure.View) TransactionRecovery {
	t.Helper()
	last := len(in.Evidence.Predecessors) - 1
	hash, err := record.NormalAuthorityHash(v.Authority)
	if err != nil {
		t.Fatal(err)
	}
	e := &in.Evidence
	e.Predecessors, e.Successor = e.Predecessors[:last], v.Authority
	e.Witnesses = slices.DeleteFunc(slices.Clone(e.Witnesses), func(w origintxn.Witness) bool { return w.Authority == hash })
	e.Equivalents = slices.DeleteFunc(slices.Clone(e.Equivalents), func(x origintxn.Equivalent) bool { return x.Authority == hash })
	e.Journals = slices.Clone(e.Journals)
	for i, j := range e.Journals {
		frames := slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			return err != nil || ref.Stream.Epoch >= v.Authority.Volumes[0].Epoch
		})
		for _, s := range v.Streams {
			if s.Stream.Origin == j.Node {
				frames = append(frames, s.Frames...)
			}
		}
		e.Journals[i].Frames = frames
	}
	in.Retain, in.Accept, in.Offered, in.Captured = nil, nil, nil, nil
	return in
}

// startInside makes the start at place p, and its images.
func startInside(t *testing.T, ran TransactionRecovery, v closure.View, p origintxn.Prefix) (*origintxn.Start, []storage.Snapshot, error) {
	t.Helper()
	x, err := RecoverTransactionPrefix(t.Context(), ran, p)
	if err != nil {
		return nil, nil, err
	}
	facts, err := x.StartFacts()
	if err != nil {
		t.Fatal(err)
	}
	v.Cut, v.Streams = p.Cut, slices.Clone(v.Streams)
	for i, s := range p.Sources {
		v.Streams[i].Anchor, v.Streams[i].Frames = s.Anchor, v.Streams[i].Frames[s.Anchor-1:s.Through]
	}
	var from *record.MixedClosureCheckpoint
	if s := ran.Evidence.Start; s != nil && s.Checkpoint.Manifest.Authority == p.Cut.Slot.Authority {
		from = &s.Checkpoint
	}
	m := look5cCheckpoint(facts.History).Manifest
	cp, err := closure.CaptureMixed(v, closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers, Start: from}, facts)
	if err != nil && strings.Contains(err.Error(), "no selected cut for volume") {
		return nil, nil, fsapi.Unsupported // no slot of that volume yet
	} else if err != nil {
		t.Fatal(err)
	}
	s, err := x.StartInside(cp)
	if err != nil {
		t.Fatal(err)
	}
	other := *cp.Mixed.Start
	other.Images = slices.Clone(other.Images)
	other.Images[0].SHA256[0] ^= 1
	cp.Mixed.Start = &other
	if _, err := x.StartInside(cp); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("a start that names other images: %v", err)
	}
	return s, x.Images(), nil
}

// behindStart is in from the start s inside predecessor at, with nothing left of what lies below.
func behindStart(t *testing.T, in TransactionRecovery, at int, s *origintxn.Start, images []storage.Snapshot) TransactionRecovery {
	t.Helper()
	cuts := map[record.OriginStream]uint64{}
	for _, c := range s.Checkpoint.Manifest.Sources {
		cuts[c.Stream] = c.Through
	}
	e, a := &in.Evidence, in.Evidence.Successor // the start may be inside of one that still runs
	if at < len(e.Predecessors) {
		a = e.Predecessors[at]
	}
	first := a.Volumes[0].Epoch
	below := func(ref record.NormalRef) bool {
		return ref.Stream.Epoch < first || ref.Sequence < cuts[ref.Stream]
	}
	rest := func(frames [][]byte) [][]byte {
		return slices.DeleteFunc(slices.Clone(frames), func(raw []byte) bool {
			ref, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			return below(ref)
		})
	}
	skipped := func(h record.Hash) bool {
		return slices.ContainsFunc(e.Predecessors[:at], func(a record.NormalAuthority) bool {
			x, err := record.NormalAuthorityHash(a)
			return err != nil || x == h
		})
	}
	e.Start, in.Images = s, images
	e.Journals = slices.Clone(e.Journals)
	for i := range e.Journals {
		e.Journals[i].Frames = rest(e.Journals[i].Frames)
	}
	e.Equivalents = slices.DeleteFunc(slices.Clone(e.Equivalents), func(x origintxn.Equivalent) bool { return skipped(x.Authority) })
	for i := range e.Equivalents {
		e.Equivalents[i].Frames = rest(e.Equivalents[i].Frames)
	}
	e.Witnesses = slices.DeleteFunc(slices.Clone(e.Witnesses), func(x origintxn.Witness) bool { return skipped(x.Authority) })
	for i, w := range e.Witnesses {
		w.Ledger, w.Disk.Ends = rest(w.Ledger), slices.Clone(w.Disk.Ends)
		for k := range w.Disk.Ends {
			w.Disk.Ends[k].Frames = maps.Clone(w.Disk.Ends[k].Frames)
			maps.DeleteFunc(w.Disk.Ends[k].Frames, func(_ uint64, ref record.NormalRef) bool { return below(ref) })
		}
		e.Witnesses[i] = w
	}
	return in
}

// The images of a start inside an authority, and what came behind it, are those of the full
// replay, at every place that a prefix takes. A service goes on from them and answers a request
// of below the start; the images of a start behind another are the same bytes as from the baseline.
func TestServiceStartsInsideAnAuthority(t *testing.T) {
	f := openTx(t, nil, nil)
	link := func(number uint64, name string) fsapi.TransactionOutcome {
		t.Helper()
		got := wait(t, f.Execute(f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil)))
		if got.State != fsapi.Committed {
			t.Fatalf("link %d: %+v", number, got)
		}
		return got
	}
	same := func(name string, got, want *TransactionHistory) {
		t.Helper()
		if !reflect.DeepEqual(withoutReceipts(got.Images()), withoutReceipts(want.Images())) || got.Baseline() != want.Baseline() || got.Generation() != want.Generation() {
			t.Fatalf("%s: another state than the full replay", name)
		}
	}
	first := link(1, "first")
	link(2, "second")
	link(3, "third")
	var sealed []origintxn.Witness
	type inside struct {
		at     int
		start  *origintxn.Start
		images []storage.Snapshot
	}
	var starts []inside
	chained := 0
	for life := range 2 {
		f.idle()
		f.down()
		next, in := f.recovery(uid(6), uid(8))
		copy(in.Evidence.Witnesses, sealed)
		v := checkpointEvidence(t, f, &in)
		sealed = slices.Clone(in.Evidence.Witnesses)
		want, err := RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range starts { // of the authority before
			got, err := RecoverTransactions(t.Context(), behindStart(t, in, s.at, s.start, s.images))
			if err != nil {
				t.Fatalf("from a start of the authority before: %v", err)
			}
			same("the authority before", got, want)
		}
		ran := whileItRan(t, in, v)
		for name, edit := range map[string]func(*TransactionRecovery){
			"offered images":  func(in *TransactionRecovery) { in.Offered = in.Images },
			"captured images": func(in *TransactionRecovery) { in.Captured = in.Images },
			"a keeper": func(in *TransactionRecovery) {
				in.Retain = func(context.Context, []origintxn.Equivalent) error { return nil }
			},
			"a last look": func(in *TransactionRecovery) { in.Accept = func(*TransactionHistory) error { return nil } },
		} {
			bad := ran
			edit(&bad)
			if _, err := RecoverTransactionPrefix(t.Context(), bad, origintxn.Prefix{}); !errors.Is(err, fsapi.Invalid) {
				t.Errorf("a prefix with %s: %v", name, err)
			}
		}
		var here []inside
		var goesOn *TransactionHistory
		for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
			p, ok := placeOf(t, v, k)
			if !ok {
				t.Fatalf("no slot %d", k)
			}
			s, images, err := startInside(t, ran, v, p)
			if err != nil {
				if !errors.Is(err, fsapi.Unsupported) {
					t.Fatalf("slot %d: %v", k, err)
				}
				continue // inside a run, between the halves of the affinity, or a volume has no slot yet
			}
			if n := len(starts); n > 0 { // made from a start of the authority before
				old := starts[int(k)%n] //nolint:gosec // small
				again, bytes, err := startInside(t, behindStart(t, ran, old.at, old.start, old.images), v, p)
				if err != nil {
					t.Fatalf("life %d slot %d, from a start: %v", life, k, err)
				}
				if !reflect.DeepEqual(withoutReceipts(bytes), withoutReceipts(images)) || again.Checkpoint.Mixed.History != s.Checkpoint.Mixed.History {
					t.Fatalf("life %d slot %d: from a start another start", life, k)
				}
			}
			if n := len(here); n > 0 { // from a start inside this authority, with nothing left below it
				old, q := here[int(k)%n], p //nolint:gosec // small
				q.Sources = slices.Clone(p.Sources)
				for i := range q.Sources {
					for _, s := range old.start.Checkpoint.Manifest.Sources {
						if s.Stream == q.Sources[i].Stream {
							q.Sources[i].Anchor = max(s.Through, 1)
						}
					}
				}
				less := behindStart(t, ran, len(ran.Evidence.Predecessors), old.start, old.images)
				again, bytes, err := startInside(t, less, v, q)
				if err != nil {
					t.Fatalf("life %d slot %d, from a start in the same authority: %v", life, k, err)
				}
				if !reflect.DeepEqual(bytes, images) {
					t.Fatalf("life %d slot %d: from a start in the same authority other images", life, k)
				}
				got, err := RecoverTransactions(t.Context(), behindStart(t, in, life, again, bytes))
				if err != nil {
					t.Fatalf("life %d slot %d, from the next start: %v", life, k, err)
				}
				same("the next start", got, want)
				chained++
			}
			bare := behindStart(t, in, life, s, images)
			got, err := RecoverTransactions(t.Context(), bare)
			if err != nil {
				t.Fatalf("life %d slot %d: %v", life, k, err)
			}
			same("trimmed", got, want)
			if goesOn == nil { // the service begins at the first start, with the most behind it
				goesOn = got
			}
			whole := in
			whole.Evidence.Start, whole.Images = s, images
			if got, err = RecoverTransactions(t.Context(), whole); err != nil {
				t.Fatalf("life %d slot %d, all there: %v", life, k, err)
			}
			same("all there", got, want)
			bare.Images = in.Images
			if _, err := RecoverTransactions(t.Context(), bare); !errors.Is(err, fsapi.Stale) && !reflect.DeepEqual(images, in.Images) {
				t.Fatalf("life %d slot %d, with the images of the first baseline: %v", life, k, err)
			}
			here = append(here, inside{life, s, images})
		}
		if len(here) < 2 {
			t.Fatalf("life %d: %d starts", life, len(here))
		}
		t.Logf("life %d: %d starts in %d slots", life, len(here), v.Cut.Slot.Serial)
		starts = append(starts, here...)
		if err := f.start(next, goesOn); err != nil {
			t.Fatal(err)
		}
		f.resumed()
		if again := wait(t, f.Execute(f.request(1, fsapi.Link, one("d/f"), two("first"), txconformance.User, nil))); !reflect.DeepEqual(again, first) {
			t.Fatalf("the repeated first request: %+v, was %+v", again, first)
		}
		link(uint64(4+life), []string{"fourth", "fifth"}[life]) //nolint:gosec // small
	}
	if chained < 3 {
		t.Fatalf("%d starts behind another in the same authority", chained)
	}
}
