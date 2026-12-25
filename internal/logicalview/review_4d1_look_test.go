package logicalview_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Attacks of the second review of r15 slice 4d-1 on Store.Unstage.

// A dropped candidate leaves nothing behind but its identity: more of them than the view
// takes claims do not fill it, the view goes on and can be restored, and the restored one
// refuses the same operation too. Each costs one identity for good, like a declined slot.
func TestLook4d1UnstageLeavesOnlyTheIdentity(t *testing.T) {
	for _, limit := range []int{0, 24} {
		f := newLedgerFixture(t, limit)
		for id := byte(50); id < 62; id++ { // Claims is 8
			g := f.stage(t, id, []byte("dropped"))
			digest, err := f.view.Stage(t.Context(), g)
			if err != nil {
				t.Fatalf("ledger %d, candidate %d: %v", limit, id, err)
			}
			o, err := f.view.Begin(t.Context()) // a reader does not hold it
			if err != nil {
				t.Fatal(err)
			}
			if err := f.view.Unstage(g.Claim, digest); err != nil {
				t.Fatal(err)
			}
			if err := o.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if got := len(f.view.Claims()); got != 0 {
			t.Fatalf("%d claims are left", got)
		}
		if use := f.view.Ledger(); limit > 0 && (use.IDs != 12 || use.WithoutEffect != 0) {
			t.Fatalf("ledger %+v", use)
		}
		restored, err := f.restoring(t, nil)
		if err != nil {
			t.Fatalf("ledger %d: a view with dropped candidates cannot be restored: %v", limit, err)
		}
		for _, v := range []*logicalview.Store{f.view, restored} {
			if _, err := v.Stage(t.Context(), f.stage(t, 55, []byte("again"))); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("ledger %d: a dropped operation again: %v", limit, err)
			}
		}
		next := f.stage(t, 70, []byte("next"))
		e := f.selectStage(t, next)
		if err := f.view.Unstage(next.Claim, e.Digest); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("a selected candidate: %v", err)
		}
		if err := f.view.Publish(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		if err := f.view.Unstage(next.Claim, e.Digest); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("a published claim: %v", err)
		}
		if got := readFile(t, f.view, f.file); got != "next" {
			t.Fatalf("the file reads %q", got)
		}
	}
}

// A candidate that is pending in a restored view can be dropped there as well, and only
// with its own digest.
func TestLook4d1UnstageAfterRestore(t *testing.T) {
	f := newViewFixture(t)
	g := f.stage(t, 50, []byte("pending"))
	digest, err := f.view.Stage(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := f.restoring(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Unstage(g.Claim, record.Hash{1}); !errors.Is(err, fsapi.Stale) {
		t.Fatal(err)
	}
	if err := restored.Unstage(g.Claim, digest); err != nil {
		t.Fatal(err)
	}
	if got := len(restored.Claims()); got != 0 {
		t.Fatalf("%d claims", got)
	}
}
