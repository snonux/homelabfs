package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Two installs of one authority at once, the other one from its look to its end between the
// look of the first and what it keeps. The first keeps nothing, and is a second install of
// what is installed: it goes on without an error, and the authority works.
func TestReviewTwoInstallsOfOneAuthorityThatBothKeep(t *testing.T) {
	w := newLookWorld(t, 115)
	for _, role := range []int{roleA, roleB, roleC} {
		w.nodes[role].r.roles.cfg.runs.othersWrites = true
	}
	a := w.nodes[roleA].r
	ended, ran, other, kept := w.hide, false, errors.New("not run"), 0
	a.roles.cfg.runs.evidence = func(ctx context.Context, x record.NormalAuthority) (runEvidence, error) {
		w.hide = ended
		e, err := w.evidence(ctx, x)
		if !ran {
			ran = true
			other = a.Install(w.one)
		}
		keep := e.Keep
		e.Keep = func(ctx context.Context, c []origintxn.Equivalent) error {
			kept++
			return keep(ctx, c)
		}
		return e, err
	}
	w.lineage = append(w.lineage, w.one)
	if err := a.Install(w.one); err != nil || other != nil || kept != 1 {
		t.Fatalf("the first %v, the other %v, %d kept", err, other, kept)
	}
	w.lineage = w.lineage[:len(w.lineage)-1]
	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
}

// An authority that has ended comes to A once more while its successor is installed there and
// has answered a client, as a late message does. It is refused, and it must not take the
// successor away: A cannot install that one a second time, since its roles are gone.
func TestReviewAnEndedAuthorityTakesNothingAway(t *testing.T) {
	w := newLookWorld(t, 116)
	for _, role := range []int{roleA, roleB, roleC} {
		w.nodes[role].r.roles.cfg.runs.othersWrites = true
	}
	a := w.nodes[roleA].r
	w.lineage = append(w.lineage, w.one)
	w.authority = w.two
	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
	late := a.Install(w.one)
	if late == nil {
		t.Fatal("an authority that has ended is installed")
	}
	if err := a.Ready(); errors.Is(err, ErrNotReady) {
		t.Errorf("the refused install took the successor away: %v\nand again: %v", late, a.Install(w.two))
	}
}
