package collateral

import (
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding E3 of the review of mb5-recorded-stop: the views come from the first request
// and rest on what a person said then. Afterwards the inventory was corrected: the view
// is in the other guest. The answer about the launch is true, a new stop would be
// refused, and the node still gets the view back as one that ended. It cannot say
// which views it means either. When this fails the gap is closed: turn it round.
func TestKnownGapARecordedStopRepeatsAWrongView(t *testing.T) {
	t.Parallel()
	r, h := newRig(t), &calls{}
	r.second(func(g string) string { return g })
	b := r.broker(r.store(), h)
	res, err := b.Submit(t.Context(), r.request())
	if err != nil || res.Outcome != fencebroker.Completed {
		t.Fatalf("%v %v", res.Outcome, err)
	}
	doc := string(must(r.source.read(r.inventory)))
	r.put(r.inventory, strings.NewReplacer(text(uid(view)), text(uid(view+1)), text(uid(view+1)), text(uid(view))).Replace(doc))
	if _, err := r.look(); !errors.Is(err, ErrInventory) || !strings.Contains(err.Error(), "is not in this guest") {
		t.Fatalf("the inventory still allows it: %v", err)
	}
	q := codec.StopQuestion{Run: uid(run), Attempt: uid(1), Nonce: record.Hash{1}, Target: r.req.Target, Proof: res.Ref}
	answer, err := b.RecordedStop(q)
	if err != nil {
		t.Fatalf("%v: the gap is closed", err)
	}
	_, first, err := codec.VerifyRecordedStop(codec.StopPins{Question: q, AllowlistSHA256: sha256.Sum256(r.raw), Allowlist: r.raw}, res.Attestation, answer)
	if err != nil || !slices.Contains(first.Views, uid(view)) {
		t.Errorf("%v %v: the gap is closed", first.Views, err)
	}
}
