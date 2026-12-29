package fsservice

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Keep the first authority's real checkpoint and sealed witnesses. A later
// authority adds another link. Neither link may appear twice on recovery.
func firstCheckpoint(t *testing.T, f *txFixture) TransactionRecovery {
	t.Helper()
	return checkpointAtEnd(t, f)
}

// checkpointAtEnd ends the present authority, captures it and starts the next one.
func checkpointAtEnd(t *testing.T, f *txFixture) TransactionRecovery {
	t.Helper()
	f.idle()
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	v := checkpointEvidence(t, f, &in)
	h, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	m := look5cCheckpoint(h.Baseline()).Manifest
	meta := closure.Meta{Checkpoint: m.Checkpoint, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers}
	cp, err := closure.CaptureMixed(v, meta, h.recovered.CheckpointFacts(v.Cut))
	if err != nil {
		t.Fatal(err)
	}
	in.Evidence.Checkpoint = &cp
	in.Offered = atAuthority(h.Images(), v.Authority)
	if err := f.start(next, h); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	return in
}

func atAuthority(images []storage.Snapshot, a record.NormalAuthority) []storage.Snapshot {
	for i, v := range a.Volumes {
		p := &images[i].Image.Position
		p.Epoch, p.Generation, p.Configuration = v.Epoch, v.Generation, v.Configuration
	}
	return images
}

func checkpointAndSuffix(t *testing.T) (TransactionRecovery, *TransactionHistory) {
	t.Helper()
	f := openTx(t, nil, nil)
	link := func(number uint64, name string) {
		r := f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil)
		if got := wait(t, f.Execute(r)); got.State != fsapi.Committed {
			t.Fatalf("link %d: %+v", number, got)
		}
	}
	link(1, "before")
	prefix := firstCheckpoint(t, f)
	link(2, "after")
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	copy(in.Evidence.Witnesses, prefix.Evidence.Witnesses)
	want, err := RecoverTransactions(t.Context(), in)
	if err != nil || len(want.recovered.Effects()) != 2 {
		t.Fatalf("need both links in full replay: %v", err)
	}
	in.Evidence.Checkpoint, in.Offered = prefix.Evidence.Checkpoint, prefix.Offered
	return in, want
}

func TestCheckpointBeforeLaterAuthority(t *testing.T) {
	in, want := checkpointAndSuffix(t)
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Images(), want.Images()) || got.Generation() != want.Generation() || got.Baseline() != want.Baseline() {
		t.Fatal("prefix and suffix differ from full replay")
	}
	in.Offered = atAuthority(want.Images(), in.Evidence.Predecessors[0])
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("later image at the earlier cut: %v", err)
	}
	in.Offered = nil
	in.Evidence.Checkpoint.Mixed.History = want.Baseline()
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("later history at the earlier cut: %v", err)
	}
}

// The checkpoint and the images of the second authority, with a third one behind it. The
// images are compared at the second one's epoch, over what the first one left too.
func TestCheckpointOfALaterAuthority(t *testing.T) {
	f := openTx(t, nil, nil)
	link := func(number uint64, name string) {
		t.Helper()
		r := f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil)
		if got := wait(t, f.Execute(r)); got.State != fsapi.Committed {
			t.Fatalf("link %d: %+v", number, got)
		}
	}
	link(1, "first")
	first := checkpointAtEnd(t, f)
	link(2, "second")
	f.idle()
	state, err := f.view.CheckpointState(t.Context(), *f.view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	second := checkpointAtEnd(t, f)
	c := second.Evidence.Checkpoint
	if len(c.Mixed.Highest) != 2 || len(c.Mixed.Answers) != 2 {
		t.Fatalf("serials %+v, %d answers", c.Mixed.Highest, len(c.Mixed.Answers))
	}
	if _, err := RecoverTransactions(t.Context(), second); err != nil { // the immediate successor
		t.Fatal(err)
	}
	link(3, "third")
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	copy(in.Evidence.Witnesses, second.Evidence.Witnesses)
	want, err := RecoverTransactions(t.Context(), in)
	if err != nil || len(want.recovered.Effects()) != 3 {
		t.Fatalf("need three links in full replay: %v", err)
	}
	in.Evidence.Checkpoint, in.Offered = c, second.Offered
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Images(), want.Images()) || got.Generation() != want.Generation() || got.Baseline() != want.Baseline() {
		t.Fatal("prefix and suffix differ from full replay")
	}
	for name, images := range map[string][]storage.Snapshot{
		"of the first authority":              first.Offered,
		"of the first, at the second's epoch": atAuthority(slices.Clone(first.Offered), in.Evidence.Predecessors[1]),
		"of the end, at the second's epoch":   atAuthority(slices.Clone(want.Images()), in.Evidence.Predecessors[1]),
		"of the second, at the first's epoch": atAuthority(slices.Clone(second.Offered), in.Evidence.Predecessors[0]),
	} {
		in.Offered = images
		if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
			t.Errorf("images %s: %v", name, err)
		}
	}
	in.Offered, in.Captured = nil, state.Versions[0].Images
	if got, err := RecoverTransactions(t.Context(), in); err != nil || !reflect.DeepEqual(got.Images(), want.Images()) {
		t.Errorf("captured images of a later authority: %v", err)
	}
	in.Captured = second.Offered // its state, with the receipts of a replay for its own write too
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Errorf("prepared images as captured ones: %v", err)
	}
}
