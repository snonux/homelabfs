package normalnode

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	mixed "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Over the disks of real nodes: a prefix of an authority that runs gives a start with its images,
// the next one is made from what lies behind that one, and once A is dead the recovery from each
// has the state of the full replay, with C's writes, A's own and the transactions on both sides.
// Behind the second start there are only ordinary writes.
func TestARecoveryStartsInsideAnAuthorityOfRealNodes(t *testing.T) {
	w := newPowerWorld(t, 633, vfs.Lose)
	look5cOn(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	turn := func(n int, theirs, own string) {
		t.Helper()
		if _, effect := w.toldC(w.asksOfC(theirs)); !effect {
			t.Fatalf("turn %d: C's client was not answered", n)
		}
		if n != 3 && !w.work(min(n, 3)) {
			t.Fatalf("turn %d: no transaction", n)
		}
		if err := w.published(w.asks(own), own); err != nil {
			t.Fatalf("turn %d: A's own write: %v", n, err)
		}
	}
	a := w.nodes[roleA].r.roles
	image, limits, _, err := a.captured(t.Context(), w.lineage[len(w.lineage)-1])
	if err != nil {
		t.Fatal(err)
	}
	recovery := func(in origintxn.RecoverInput) fsservice.TransactionRecovery {
		return fsservice.TransactionRecovery{Evidence: in, Images: []storage.Snapshot{image}, Limits: limits, MaxBytes: a.cfg.Limits.WithDefaults().MaxSnapshotBytes}
	}
	type start struct {
		*origintxn.Start
		images []storage.Snapshot
	}
	starts := []start{}
	for n, names := range [][2]string{{"five", "own"}, {"four", "last"}, {"six", "more"}} {
		turn(n+1, names[0], names[1])
		in, from := recovery(w.whileARuns()), (*origintxn.Start)(nil)
		if n > 0 {
			from = starts[n-1].Start
			in.Evidence.Start, in.Images = from, starts[n-1].images
		}
		s, images := w.startHere(in, from)
		starts = append(starts, start{s, images})
		// What A shows there is the prefix's state, but for the epoch of older receipts.
		view := w.closure().view
		state, err := view.CheckpointState(t.Context(), *view.Frontiers().Visible)
		if err != nil {
			t.Fatal(err)
		}
		if shown, made := state.Versions[0].Images[0].Image, images[0].Image; !reflect.DeepEqual(shown.Entries, made.Entries) || !reflect.DeepEqual(shown.Objects, made.Objects) {
			t.Fatalf("turn %d: the prefix has %+v, A shows %+v", n+1, made.Entries, shown.Entries)
		}
	}
	if m := starts[2].Checkpoint.Manifest; slices.ContainsFunc(m.Slots, func(s record.SlotMapping) bool { return s.Grant.Kind != record.NormalGrantKind }) {
		t.Fatal("the last start has a phase slot")
	}
	turn(4, "seven", "end")

	w.cut(true)
	all := recovery(w.mixedInput())
	all.Retain = func(context.Context, []origintxn.Equivalent) error { return nil }
	want, err := fsservice.RecoverTransactions(t.Context(), all)
	if err != nil {
		t.Fatal(err)
	}
	bare := func(h *fsservice.TransactionHistory) storage.Image {
		x := storage.CopyImage(h.Images()[0].Image)
		x.Receipts = nil
		return x
	}
	for i, s := range starts {
		all.Evidence.Start, all.Images = s.Start, s.images
		got, err := fsservice.RecoverTransactions(t.Context(), all)
		if err != nil {
			t.Fatalf("from start %d: %v", i, err)
		}
		if !reflect.DeepEqual(bare(got), bare(want)) {
			t.Fatalf("from start %d the successor begins from other images", i)
		}
		all.Images = []storage.Snapshot{image}
		if _, err := fsservice.RecoverTransactions(t.Context(), all); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("start %d over the first images: %v", i, err)
		}
	}
}

// whileARuns is what the authority that runs has: the disks as they are here, read as if A and B
// had died, and then given to that authority.
func (w *powerWorld) whileARuns() origintxn.RecoverInput {
	w.t.Helper()
	old, ended := w.authority, w.ended
	w.authority.RegistryRevision++
	w.authority.ManifestVersion++
	w.authority.Volumes = slices.Clone(old.Volumes)
	w.authority.Volumes[0].Epoch++
	w.ended = append(slices.Clone(ended), w.nodes[roleA].launch, w.nodes[roleB].launch)
	in := w.mixedInput()
	w.authority, w.ended = old, ended
	last := len(in.Predecessors) - 1
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		w.t.Fatal(err)
	}
	if h, err := record.NormalAuthorityHash(in.Predecessors[last]); err != nil || h != hash {
		w.t.Fatalf("the last predecessor is not the authority that runs: %v", err)
	}
	in.Successor, in.Predecessors = in.Predecessors[last], in.Predecessors[:last]
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(x origintxn.Witness) bool { return x.Authority == hash })
	in.Equivalents = slices.DeleteFunc(slices.Clone(in.Equivalents), func(x origintxn.Equivalent) bool { return x.Authority == hash })
	return in
}

// startHere is the start at the end of what the authority has, with its images. It is made behind
// the start from, if there is one, with no frame below that one's cuts.
func (w *powerWorld) startHere(in fsservice.TransactionRecovery, from *origintxn.Start) (*origintxn.Start, []storage.Snapshot) {
	t := w.t
	t.Helper()
	v := journalView(t, in.Evidence.Successor, in.Evidence)
	meta := mixed.Meta{Checkpoint: record.UUID{1},
		Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}
	if from != nil {
		meta.Start = &from.Checkpoint
		for i, s := range v.Streams {
			for _, c := range from.Checkpoint.Manifest.Sources {
				if c.Stream == s.Stream {
					v.Streams[i].Anchor = max(c.Through, 1)
				}
			}
			v.Streams[i].Frames = s.Frames[v.Streams[i].Anchor-1:]
		}
		in.Evidence.Journals = slices.Clone(in.Evidence.Journals)
		for i, j := range in.Evidence.Journals {
			in.Evidence.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
				ref, err := record.NormalReference(raw)
				return err != nil || slices.ContainsFunc(v.Streams, func(s mixed.Stream) bool { return s.Stream == ref.Stream && ref.Sequence < s.Anchor })
			})
		}
	}
	p := origintxn.Prefix{Cut: v.Cut}
	for _, s := range v.Streams {
		ref, err := record.NormalReference(s.Frames[len(s.Frames)-1])
		if err != nil {
			t.Fatal(err)
		}
		p.Sources = append(p.Sources, record.SourceCut{Stream: s.Stream, Anchor: s.Anchor, Through: ref.Sequence, Last: &ref})
	}
	prefix, err := fsservice.RecoverTransactionPrefix(t.Context(), in, p)
	if err != nil {
		t.Fatalf("the prefix: %v", err)
	}
	facts, err := prefix.StartFacts()
	if err != nil {
		t.Fatal(err)
	}
	cp, err := mixed.CaptureMixed(v, meta, facts)
	if err != nil {
		t.Fatalf("the capture: %v", err)
	}
	s, err := prefix.StartInside(cp)
	if err != nil {
		t.Fatalf("the start: %v", err)
	}
	return s, prefix.Images()
}
