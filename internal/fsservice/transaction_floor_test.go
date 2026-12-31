package fsservice

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// A recovery WithoutReceipts makes the files of one with them, and says the operation of each receipt that it left out. It
// makes the same images from every start: those of before the rule, which still have receipts, and those without.
func TestARecoveryWithoutReceipts(t *testing.T) {
	in, v := review6bTwoLives(t)
	want, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	bare := in
	bare.WithoutReceipts = true
	got, err := RecoverTransactions(t.Context(), bare)
	if err != nil {
		t.Fatal(err)
	}
	var used []fsapi.UUID
	for i, s := range want.Images() {
		image := got.Images()[i].Image
		if len(image.Receipts) != 0 || image.ReceiptFloor != image.Position.Sequence {
			t.Fatalf("%d receipts, and %d with a floor of %d at %d", len(s.Image.Receipts), len(image.Receipts), image.ReceiptFloor, image.Position.Sequence)
		}
		for _, r := range s.Image.Receipts {
			used = append(used, r.ID)
		}
		image.ReceiptFloor = 0
		if s.Image.Receipts = nil; !reflect.DeepEqual(image, s.Image) || !slices.EqualFunc(got.Images()[i].Data, s.Data, bytes.Equal) {
			t.Fatal("other files")
		}
	}
	slices.SortFunc(used, func(a, b fsapi.UUID) int { return bytes.Compare(a[:], b[:]) })
	if used = slices.Compact(used); len(used) == 0 || !slices.Equal(got.Used(), used) || got.Baseline() != want.Baseline() || want.Used() != nil {
		t.Fatalf("the operations %v, want %v", got.Used(), used)
	}

	ran, starts := whileItRan(t, in, v), 0
	for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
		p, ok := placeOf(t, v, k)
		if !ok {
			t.Fatalf("no slot %d", k)
		}
		for _, without := range []bool{false, true} {
			ran.WithoutReceipts = without
			s, images, err := startInside(t, ran, v, p)
			if errors.Is(err, fsapi.Unsupported) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			from := behindStart(t, bare, len(in.Evidence.Predecessors)-1, s, images)
			again, err := RecoverTransactions(t.Context(), from)
			if err != nil {
				t.Fatalf("from slot %d: %v", k, err)
			}
			if !reflect.DeepEqual(again.Images(), got.Images()) || len(again.Used()) < len(used) {
				t.Fatalf("from slot %d, a start without receipts %v: other images, or %d of %d operations", k, without, len(again.Used()), len(used))
			}
			starts++
		}
	}
	if starts < 4 {
		t.Fatalf("%d starts", starts)
	}

	for what, edit := range map[string]func(*TransactionRecovery){
		"offered":  func(in *TransactionRecovery) { in.Offered = want.Images() },
		"captured": func(in *TransactionRecovery) { in.Captured = want.Images() },
	} {
		bad := bare
		edit(&bad)
		if _, err := RecoverTransactions(t.Context(), bad); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("%s images: %v", what, err)
		}
	}
}

// No image refuses the operation of a receipt that it gave up, so the recovery does.
func TestAnOperationTookEffectTwice(t *testing.T) {
	f := openTx(t, nil, nil)
	wait(t, f.Execute(f.request(1, fsapi.Link, one("d/f"), two("first"), txconformance.User, nil)))
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	checkpointEvidence(t, f, &in)
	in.WithoutReceipts = true
	h, err := RecoverTransactions(t.Context(), in)
	if err != nil || len(h.Used()) == 0 {
		t.Fatal(err)
	}
	before := h.Images()
	op := storage.Operation{ID: h.Used()[0], Position: before[0].Image.Position}
	if err := h.project(t.Context(), in, op); !errors.Is(err, fsapi.Stale) || !reflect.DeepEqual(before, h.Images()) {
		t.Fatal(err)
	}
}
