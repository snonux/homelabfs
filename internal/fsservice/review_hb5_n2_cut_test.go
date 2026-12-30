package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Retired claims that name several launches in one journal, or in the wrong order,
// against the last frame of that journal. The rule under attack: a journal
// belongs to the last launch that A gave a grant in it, and those before it ended.
func TestReviewHb5N2RetiredOwners(t *testing.T) {
	claims := func(launches ...byte) logicalview.RetiredClaims {
		return func(visit func(logicalview.Claim) error) error {
			for _, l := range launches {
				ref := lifetimeRef(3, l, 1, 1, kindPart)
				if err := visit(logicalview.Claim{Stage: logicalview.Stage{Origin: ref.Stream, OriginLaunch: ref.Creator}}); err != nil {
					return err
				}
			}
			return nil
		}
	}
	for name, tc := range map[string]struct {
		last    record.NormalRef
		retired logicalview.RetiredClaims
		next    record.NormalRef
		want    bool
	}{
		"the finisher goes on":                         {lifetimeRef(3, 2, 1, 8, kindResult), claims(1), lifetimeRef(3, 2, 1, 9, kindPart), true},
		"the finisher in its own":                      {lifetimeRef(3, 2, 1, 8, kindResult), claims(1), lifetimeRef(3, 2, 2, 1, kindPart), true},
		"the ended owner elsewhere":                    {lifetimeRef(3, 2, 1, 8, kindResult), claims(1), lifetimeRef(3, 1, 4, 1, kindPart), false},
		"owner of two, elsewhere":                      {lifetimeRef(3, 2, 1, 8, kindResult), claims(1, 2), lifetimeRef(3, 2, 2, 1, kindPart), false},
		"a third finished it, the second elsewhere":    {lifetimeRef(3, 3, 1, 8, kindResult), claims(1, 2), lifetimeRef(3, 2, 4, 1, kindPart), false},
		"last frame of a launch that a later followed": {lifetimeRef(3, 1, 1, 8, kindResult), claims(1, 2), lifetimeRef(3, 1, 1, 9, kindPart), false},
	} {
		pos, err := cutPositions(lifetimeCut(tc.last), tc.retired)
		if got := err == nil && pos.take(tc.next); got != tc.want {
			t.Errorf("%s: taken %v, want %v (%v)", name, got, tc.want, err)
		}
	}
}
