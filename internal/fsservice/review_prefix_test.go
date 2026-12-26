package fsservice

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// A genuine receipt from the final epoch for the same operation at the
// same sequence is stale at the checkpoint. Do not retain anything first.
func TestReviewPrefixRejectsFinalReceipt(t *testing.T) {
	in, final := checkpointAndSuffix(t)
	in.Retain = func(context.Context, []origintxn.Equivalent) error {
		t.Fatal("retained evidence before proving the offered image")
		return nil
	}
	for i, offered := range in.Offered {
		for j, r := range offered.Image.Receipts {
			later := final.Images()[i].Image.Receipts[j]
			if later.SHA256 == r.SHA256 || later.ID != r.ID || later.Sequence != r.Sequence {
				continue
			}
			offered.Image.Receipts = slices.Clone(offered.Image.Receipts)
			offered.Image.Receipts[j] = later
			in.Offered[i] = offered
			if err := storage.ValidateSnapshot(offered, in.Limits, in.MaxBytes); err != nil {
				t.Fatalf("need a valid snapshot: %v", err)
			}
			if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("receipt from final epoch: %v", err)
			}
			return
		}
	}
	t.Fatal("no receipt changed across the epoch boundary")
}

// After the checkpoint the first answer is retired, a later answer is
// negative and a third authority commits. Only the last adds an effect.
func TestReviewPrefixRetirementAndThirdAuthority(t *testing.T) {
	f := openTx(t, nil, nil)
	link := func(number uint64, name string) fsapi.TransactionOutcome {
		return wait(t, f.Execute(f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil)))
	}
	if link(1, "kept").State != fsapi.Committed {
		t.Fatal("first link failed")
	}
	first := firstCheckpoint(t, f)
	if got := wait(t, f.retire(1, false)); got.RetiredThrough != 1 {
		t.Fatalf("retire: %+v", got)
	}
	if link(2, "kept").State == fsapi.Committed {
		t.Fatal("link to existing name")
	}
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	if link(3, "third").State != fsapi.Committed {
		t.Fatal("third link failed")
	}
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	copy(in.Evidence.Witnesses, first.Evidence.Witnesses)
	final, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	in.Offered, in.Evidence.Checkpoint = first.Offered, first.Evidence.Checkpoint
	slices.Reverse(in.Offered)
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got.recovered.CheckpointEffects() != 1 || len(got.recovered.Effects()) != 2 || !reflect.DeepEqual(got.Images(), final.Images()) {
		t.Fatal("retirement or later effect changed the cut")
	}
	reviewPrefixLaterFloor(t, in, final)
}

func reviewPrefixLaterFloor(t *testing.T, in TransactionRecovery, final *TransactionHistory) {
	t.Helper()
	c := *in.Evidence.Checkpoint
	later := final.recovered.CheckpointFacts(c.Manifest.Cut)
	if reflect.DeepEqual(c.Mixed.Sessions, later.Sessions) {
		t.Fatal("no change in floors")
	}
	c.Mixed.Sessions = later.Sessions
	if _, err := record.EncodeMixedClosureCheckpoint(c); err != nil {
		t.Fatal(err)
	}
	in.Evidence.Checkpoint = &c
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("copied in a later floor: %v", err)
	}
}

// A terminal refusal adds an answer and no change of the image. An effect
// count of zero does not mean that no prefix needs verification.
func TestReviewPrefixZeroEffects(t *testing.T) {
	f := openTx(t, nil, nil)
	denied := f.request(1, fsapi.Link, one("d/f"), two("t/existing"), txconformance.User, nil)
	if wait(t, f.Execute(denied)).State == fsapi.Committed {
		t.Fatal("unexpected success")
	}
	first := firstCheckpoint(t, f)
	allowed := f.request(2, fsapi.Link, one("d/f"), two("after"), txconformance.User, nil)
	if wait(t, f.Execute(allowed)).State != fsapi.Committed {
		t.Fatal("missing suffix")
	}
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	copy(in.Evidence.Witnesses, first.Evidence.Witnesses)
	in.Offered, in.Evidence.Checkpoint = first.Offered, first.Evidence.Checkpoint
	got, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Evidence.Checkpoint.Mixed.Answers) != 1 || got.recovered.CheckpointEffects() != 0 || len(got.recovered.Effects()) != 1 {
		t.Fatal("refusal must not take the place of the first later effect")
	}
	in.Evidence.Checkpoint.Mixed.Answers = nil
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("omitted earlier refusal: %v", err)
	}
}
