package fencebroker_test

// Second review of host-boot-succession (docs/reviews/REVIEW-ad5-hostboot.md, "Part 2"). A test with Shows in its name passes while its finding
// is there.

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// Finding 5. A record comes before the start. The guard dies right behind the record of the next launch: no permit was made, and nobody handed the
// guest its new launch. The guest then comes up in the old one, past the guard, by a configuration that is open for a moment. The newest
// record is of this boot, so the broker takes the guest that is there for the recorded one, and calls the launch over that runs. An inventory that names the launch by the records, and
// not by what is in the guest, does not notice it.
func TestReviewHostBoot2ShowsARecordThatNoStartFollowed(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	old, next := r.Old(0), r.Fresh(1)
	r.starts(old)
	r.boots(machine(1, 2))
	r.Runs(0, true)
	r.denies("the guest is there, with no record", old, old, fencebroker.ErrStanding, "went round")
	r.Runs(0, false)
	r.starts(next) // the record, and then the guard is dead
	r.Runs(0, true)
	r.denies("an inventory that looked into the guest", old, old, fencebroker.ErrCollateral, "started last")
	if s, err := r.ended(old, next); err != nil || s.Succession.Ran != machine(1, 1).Boot {
		t.Fatalf("finding 5 is cured, turn this round: %+v, %v", s.Succession, err)
	}
}
