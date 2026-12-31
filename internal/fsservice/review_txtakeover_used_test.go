package fsservice

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// An attack of the second look at images without receipts (part 15, item 8): which transactions does the ledger of a successor's view know,
// if the recovery began at a start? The view's own ID of one is TransactionClaim, and the table of a start has the operation.
func TestReviewTxUsedBehindAStart(t *testing.T) {
	in, v := review6bTwoLives(t)
	in.WithoutReceipts = true
	whole, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	ran := whileItRan(t, in, v)
	tried := 0
	for k := uint64(1); k <= v.Cut.Slot.Serial; k++ {
		p, ok := placeOf(t, v, k)
		if !ok {
			t.Fatal(k)
		}
		s, images, err := startInside(t, ran, v, p)
		if errors.Is(err, fsapi.Unsupported) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		again, err := RecoverTransactions(t.Context(), behindStart(t, in, len(in.Evidence.Predecessors)-1, s, images))
		if err != nil {
			t.Fatal(err)
		}
		claims, unknown, answered := 0, 0, 0
		known := map[fsapi.UUID]bool{}
		for _, a := range s.Checkpoint.Mixed.Answers {
			known[transactionClaim(a.ID)] = true
		}
		for _, id := range whole.Used() { // from the first baseline: the claims that the live view had
			claims++
			if !slices.Contains(again.Used(), id) {
				unknown++
				if known[id] {
					answered++
				}
			}
		}
		t.Logf("start at slot %d: %d of %d view IDs are not in the ledger of the successor; the start's answers name %d of them", k, unknown, claims, answered)
		tried++
	}
	if tried == 0 {
		t.Fatal("no start")
	}
}
