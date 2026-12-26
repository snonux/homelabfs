package fsservice

import (
	"errors"
	"reflect"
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
