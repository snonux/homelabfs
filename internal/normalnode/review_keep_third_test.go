package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn"
)

// The other order of TestReviewAnInstallWithAnOldLookDoesNotStandInTheWay: the first
// authority begins its look after the second one, and before the second one keeps. So its look
// is the latest and finds no place for itself yet. It is installed and answers a client, and
// the place that the second one keeps then must not refuse the second one for good.
func TestReviewALaterLookBesideAKeepDoesNotStandInTheWay(t *testing.T) {
	w := newLookWorld(t, 114)
	for _, role := range []int{roleA, roleB, roleC} {
		w.nodes[role].r.roles.cfg.runs.othersWrites = true
	}
	a := w.nodes[roleA].r
	w.lineage = append(w.lineage, w.one)
	for _, role := range []int{roleB, roleC} {
		if err := w.nodes[role].r.Install(w.one); err != nil {
			t.Fatal(err)
		}
	}
	ended, ran, worked := w.hide, false, false
	var first error
	w.hide = func(e *runEvidence) {
		ended(e)
		keep := e.Keep
		if len(e.Predecessors) < 2 {
			return // not the second one's
		}
		e.Keep = func(ctx context.Context, c []origintxn.Equivalent) error {
			if !ran {
				ran = true
				if first = a.Install(w.one); first == nil {
					for _, role := range []int{roleA, roleB} {
						if err := w.nodes[role].r.ExpectIncarnation(w.nodes[roleC].launch); err != nil {
							t.Error(err)
						}
					}
					w.net.open(roleA, roleB)
					w.net.open(roleA, roleC)
					worked = w.work(2)
				}
			}
			return keep(ctx, slices.Clone(c))
		}
	}
	err := a.Install(w.two)
	if !ran {
		t.Fatalf("the second authority keeps nothing: %v", err)
	}
	t.Logf("the first: %v, worked %v; the second: %v", first, worked, err)
	if err == nil {
		if !errors.Is(first, errAuthorityEnded) {
			t.Fatalf("both are installed, the first one behind what the second one kept: %v", first)
		}
		return
	}
	if err := a.Install(w.two); err != nil {
		t.Fatalf("again, with a new look: %v", err)
	}
	if got := w.names(); worked && got != script[1][1] {
		t.Fatalf("the second authority shows %q, and the client was told %q", got, script[1][1])
	}
}
