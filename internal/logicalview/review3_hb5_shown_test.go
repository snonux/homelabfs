package logicalview_test

import (
	"bytes"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Last look at the stage transfer (6ee7ed71c): Shown is a copy of Frontiers().Visible that
// is kept by hand at every place that sets the frontier. The author's test covers a
// transaction. These are the others: an ordinary publication, a restore and Close.
func TestReview3ShownFollowsTheVisibleFrontier(t *testing.T) {
	f := newViewFixture(t)
	same := func(when string, s *logicalview.Store, shows bool) {
		t.Helper()
		got, want := s.Shown(), s.Frontiers().Visible
		if (got != nil) != shows || (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Fatalf("%s: Shown is %+v, the visible frontier %+v", when, got, want)
		}
	}
	same("a new view", f.view, false)
	g := f.stage(t, 50, []byte("next"))
	digest, err := f.view.Stage(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	e := evidence(g, digest)
	if err := f.view.Select(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	same("a selected cut", f.view, false)
	e.Acks = slices.Clone(f.config.Domains)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	same("after a publication", f.view, true)
	if got := f.view.Shown(); got != nil {
		got.Slot.Serial += 7 // the caller's own copy
	}
	same("after a caller changed its copy", f.view, true)

	restored, err := logicalview.Restore(t.Context(), f.config, bytes.NewReader(recoveryBytes(t, f.view)), []byte("recovery"))
	if err != nil {
		t.Fatal(err)
	}
	same("a restored view", restored, true)
	for _, durable := range []bool{false, true} {
		if err := restored.MarkBacking(t.Context(), e.Selected, durable, []byte("backing")); err != nil {
			t.Fatal(err)
		}
	}
	if err := restored.Retire(t.Context(), e.Selected, []fsapi.UUID{g.Claim}, []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	same("a view that retired its claim", restored, true)
	if err := restored.Close(); err != nil {
		t.Fatal(err)
	}
	same("a closed view", restored, false)
}
