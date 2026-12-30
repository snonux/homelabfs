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

// proveStart and errNoPlace are Make and ErrNoPlace of the package startproof, which imports this one:
// transaction_startproof_test.go sets them.
var (
	proveStart func(context.Context, TransactionRecovery, uint64) (*origintxn.Start, []storage.Snapshot, error)
	errNoPlace error
)

// ForStartproof gives the tests here what they check of the package startproof.
func ForStartproof(prove func(context.Context, TransactionRecovery, uint64) (*origintxn.Start, []storage.Snapshot, error), noPlace error) {
	proveStart, errNoPlace = prove, noPlace
}

// Two nodes prove each start in turn for themselves, over two authorities: one has all that the
// authority wrote by the end, the other nothing below its last start and nothing behind the slot. They
// find the same start and the same images, byte for byte, and a recovery goes on from each.
func TestEachNodeProvesTheSameStart(t *testing.T) {
	f := openTx(t, nil, nil)
	link := func(number uint64, name string) {
		t.Helper()
		if got := wait(t, f.Execute(f.request(number, fsapi.Link, one("d/f"), two(name), txconformance.User, nil))); got.State != fsapi.Committed {
			t.Fatalf("link %d: %+v", number, got)
		}
	}
	link(1, "first")
	link(2, "second")
	var last *origintxn.Start
	var images []storage.Snapshot
	at := 0 // the authority that last is inside of
	var sealed []origintxn.Witness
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
		ran, made, none := whileItRan(t, in, v), 0, 0
		for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
			all, less := ran, ran
			if last != nil {
				all.Evidence.Start, all.Images = last, images
				less = behindStart(t, ran, at, last, images)
			}
			p, err := origintxn.PrefixAt(ran.Evidence.Successor, less.Evidence.Start, less.Evidence.Journals, k)
			if err != nil {
				t.Fatal(err)
			}
			if less.Evidence.Journals, err = p.Within(ran.Evidence.Successor, less.Evidence.Journals); err != nil {
				t.Fatal(err)
			}
			a, theirs, err := proveStart(t.Context(), all, k)
			b, ours, errB := proveStart(t.Context(), less, k)
			if errors.Is(err, errNoPlace) && errors.Is(errB, errNoPlace) {
				none++
				continue
			}
			if err != nil || errB != nil {
				t.Fatalf("life %d slot %d: %v, %v", life, k, err, errB)
			}
			if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(theirs, ours) {
				t.Fatalf("life %d slot %d: the nodes make the starts %x and %x", life, k, a.Digest[:4], b.Digest[:4])
			}
			if m := a.Checkpoint.Manifest; (m.Predecessor == nil) != (last == nil) || last != nil && *m.Predecessor != last.Digest || m.Cut.Slot.Serial != k {
				t.Fatalf("life %d slot %d: %+v", life, k, m.Cut)
			}
			last, images, at, made = a, theirs, life, made+1
			got, err := RecoverTransactions(t.Context(), behindStart(t, in, life, last, images))
			if err != nil {
				t.Fatalf("life %d slot %d: %v", life, k, err)
			}
			if !reflect.DeepEqual(withoutReceipts(got.Images()), withoutReceipts(want.Images())) || got.Baseline() != want.Baseline() || got.Generation() != want.Generation() {
				t.Fatalf("life %d slot %d: another state than the full replay", life, k)
			}
		}
		if made < 2 || none == 0 {
			t.Fatalf("life %d: %d starts, %d slots without", life, made, none)
		}
		if _, _, err := proveStart(t.Context(), ran, v.Cut.Slot.Serial+1); !errors.Is(err, fsapi.Unavailable) || errors.Is(err, errNoPlace) {
			t.Fatalf("a slot that is not there yet: %v", err)
		}
		if life == 0 {
			if err := f.start(next, want); err != nil {
				t.Fatal(err)
			}
			f.resumed()
			link(3, "third")
		}
	}
}

// A slot that is not whole on this disk yet is waited for, and is no reason to take another one.
func TestProveStartWaitsForAWholeSlot(t *testing.T) {
	f := openTx(t, nil, nil)
	for i, name := range []string{"first", "second"} {
		if got := wait(t, f.Execute(f.request(uint64(i+1), fsapi.Link, one("d/f"), two(name), txconformance.User, nil))); got.State != fsapi.Committed { //nolint:gosec // small
			t.Fatalf("%+v", got)
		}
	}
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	v := checkpointEvidence(t, f, &in)
	ran, k := whileItRan(t, in, v), v.Cut.Slot.Serial
	if _, _, err := proveStart(t.Context(), ran, k); err != nil {
		t.Fatal(err)
	}
	missing := 0
	for i, j := range ran.Evidence.Journals {
		for n, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if _, accepted := r.Payload.(record.MemoryAcceptance); accepted || r.Stream.Epoch != v.Authority.Volumes[0].Epoch {
				continue
			}
			less := ran
			less.Evidence.Journals = slices.Clone(ran.Evidence.Journals)
			less.Evidence.Journals[i].Frames = slices.Delete(slices.Clone(j.Frames), n, n+1)
			missing++
			if _, _, err := proveStart(t.Context(), less, k); !errors.Is(err, fsapi.Unavailable) || errors.Is(err, errNoPlace) {
				t.Errorf("without frame %d of kind %T: %v", n, r.Payload, err)
			}
		}
	}
	if missing < 10 {
		t.Fatal(missing)
	}
}
