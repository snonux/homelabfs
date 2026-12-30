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
// and once A is dead the recovery from there has the state of the full replay, with C's writes,
// A's own and the transactions on both sides of the place.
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
		if !w.work(n) {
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
	turn(1, "five", "own")

	// The disks as they are here, read as if A and B had died, then given to the authority that runs.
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
		t.Fatal(err)
	}
	if h, err := record.NormalAuthorityHash(in.Predecessors[last]); err != nil || h != hash {
		t.Fatalf("the last predecessor is not the authority that runs: %v", err)
	}
	in.Successor, in.Predecessors = in.Predecessors[last], in.Predecessors[:last]
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(x origintxn.Witness) bool { return x.Authority == hash })
	in.Equivalents = slices.DeleteFunc(slices.Clone(in.Equivalents), func(x origintxn.Equivalent) bool { return x.Authority == hash })

	v := journalView(t, old, in)
	p := origintxn.Prefix{Cut: v.Cut}
	for _, s := range v.Streams {
		ref, err := record.NormalReference(s.Frames[len(s.Frames)-1])
		if err != nil {
			t.Fatal(err)
		}
		p.Sources = append(p.Sources, record.SourceCut{Stream: s.Stream, Anchor: 1, Through: ref.Sequence, Last: &ref})
	}
	prefix, err := fsservice.RecoverTransactionPrefix(t.Context(), recovery(in), p)
	if err != nil {
		t.Fatalf("the prefix: %v", err)
	}
	facts, err := prefix.StartFacts()
	if err != nil {
		t.Fatal(err)
	}
	cp, err := mixed.CaptureMixed(v, mixed.Meta{Checkpoint: record.UUID{1},
		Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
		Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}, facts)
	if err != nil {
		t.Fatalf("the capture: %v", err)
	}
	start, err := prefix.StartInside(cp)
	if err != nil {
		t.Fatalf("the start: %v", err)
	}
	// What A shows there is the prefix's state, but for the epoch of older receipts.
	view := w.closure().view
	state, err := view.CheckpointState(t.Context(), *view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	if shown, made := state.Versions[0].Images[0].Image, prefix.Images()[0].Image; !reflect.DeepEqual(shown.Entries, made.Entries) || !reflect.DeepEqual(shown.Objects, made.Objects) {
		t.Fatalf("the prefix has %+v, A shows %+v", made.Entries, shown.Entries)
	}

	turn(2, "four", "last")
	w.cut(true)
	all := recovery(w.mixedInput())
	all.Retain = func(context.Context, []origintxn.Equivalent) error { return nil }
	want, err := fsservice.RecoverTransactions(t.Context(), all)
	if err != nil {
		t.Fatal(err)
	}
	all.Evidence.Start, all.Images = start, prefix.Images()
	got, err := fsservice.RecoverTransactions(t.Context(), all)
	if err != nil {
		t.Fatalf("from the start: %v", err)
	}
	bare := func(h *fsservice.TransactionHistory) storage.Image {
		x := storage.CopyImage(h.Images()[0].Image)
		x.Receipts = nil
		return x
	}
	if !reflect.DeepEqual(bare(got), bare(want)) {
		t.Fatal("from the start the successor begins from other images")
	}
	all.Images = []storage.Snapshot{image}
	if _, err := fsservice.RecoverTransactions(t.Context(), all); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("over the first images: %v", err)
	}
}
