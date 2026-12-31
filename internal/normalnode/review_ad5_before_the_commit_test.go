package normalnode

// Attacks on what I3 prepares and on what the next takeover makes of it (docs/reviews/REVIEW-ad5-before-the-commit.md).

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// underSuccessor is u whose authority came of a takeover, with node 2 as its partner C. Node 3 is its sequencer B, node 4 the one that was given up.
func underSuccessor(u *unopened) record.NormalAuthority {
	a := u.auth
	a.ManifestVersion = 2
	a.OwnerPartner = record.Launch{Node: id(2), Incarnation: id(21)}
	return a
}

func (u *unopened) looksUnder(a record.NormalAuthority) planDisk {
	u.t.Helper()
	d := planDisk{self: id(2), authority: a}
	before, still := u.c.still()
	if !still {
		u.t.Fatal("somebody writes")
	}
	u.c.lookUnopened(u.t.Context(), a, u.hash(), before, &d)
	return d
}

// onlyOpened leaves the journal of the launch 21 with its first frame alone, as I3 leaves it, and no copy of anything.
func (u *unopened) onlyOpened() {
	u.t.Helper()
	for n := uint64(2); n < u.next; n++ {
		u.must(os.Remove(u.at(u.own, n)))
	}
	u.must(os.RemoveAll(filepath.Join(u.dir, "replica-v3")))
}

// Finding 1. A journal without a frame beside a whole one: of a launch that ended behind the making of its directory, or in the write of its first
// frame. Nothing was ever in it. It is as with the whole one alone; without that the missing copy of B counts, and the promise has no frame to name.
func TestReviewCommitAnEmptyJournalIsPassedOver(t *testing.T) {
	for name, x := range map[string]struct {
		ruin  func(*unopened)
		named bool
	}{
		"only an empty one": {func(u *unopened) {
			u.must(os.RemoveAll(u.at(u.own, 0)))
			u.must(os.Mkdir(u.at(originStream(u.auth, id(2), id(66)), 0), 0o700))
		}, false},
		"one journal":                           {func(*unopened) {}, true},
		"an empty one behind it":                {func(u *unopened) { u.must(os.Mkdir(u.at(originStream(u.auth, id(2), id(66)), 0), 0o700)) }, true},
		"an empty one before it":                {func(u *unopened) { u.must(os.Mkdir(u.at(originStream(u.auth, id(2), id(60)), 0), 0o700)) }, true},
		"a first frame that was cut, behind it": {func(u *unopened) { u.write(u.at(originStream(u.auth, id(2), id(66)), 1), nil) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUnopened(t)
			u.onlyOpened()
			x.ruin(u)
			u.c.journals.cuts.Store(true)
			a := underSuccessor(u)
			if d := u.looksUnder(a); d.all() != x.named {
				t.Errorf("the look: %t %v", d.all(), d.doubt())
			}
			ref, ok, err := u.c.openedUnder(t.Context(), a)
			if ok := err == nil && ok && ref.Kind == record.NormalOpen; ok != x.named {
				t.Errorf("the promise: %+v %t %v", ref, ok, err)
			}
		})
	}
}

// What C once confirmed of a journal of B counts, though the frame that says so is an idle one.
func TestReviewCommitAConfirmedCopyIsGone(t *testing.T) {
	u := newUnopened(t)
	u.must(os.RemoveAll(filepath.Join(u.dir, "replica-v3")))
	if d := u.looksUnder(underSuccessor(u)); d.all() || !strings.Contains(d.doubt().Error(), "this node confirmed frames of it") {
		t.Fatal(d.all(), d.doubt())
	}
}

// Finding 2. The journal of the launch that the authority names is gone, and so is every copy of B's. Only a later launch of C, which never served, has a
// frame here. Since I3 the named launch has one for sure, so this disk lost something, and maybe a write that a client was told of.
func TestReviewCommitTheJournalOfTheNamedLaunchIsGone(t *testing.T) {
	u := newUnopened(t)
	u.must(errors.Join(os.RemoveAll(filepath.Join(u.dir, "replica-v3")), os.RemoveAll(u.at(u.own, 0))))
	later := originStream(u.auth, id(2), id(66))
	raw, err := record.EncodeNormal(receiver.OpeningOf(later, record.Launch{Node: id(2), Incarnation: id(22)}, trimLimits))
	u.must(err)
	u.write(u.at(later, 1), raw)
	if d := u.looksUnder(underSuccessor(u)); d.all() || !strings.Contains(d.doubt().Error(), "copy") {
		t.Fatal(d.all(), d.doubt())
	}
}

// Second look. What an own journal lost is not passed over as an empty one: neither the frames of the named launch, whatever is left of its
// journal, nor the first ones of a later launch. A later one that lost all of its frames had nothing that a client was told of.
func TestReviewCommitAJournalThatLostItsFrames(t *testing.T) {
	later := func(u *unopened) record.OriginStream { return originStream(u.auth, id(2), id(66)) }
	for name, x := range map[string]struct {
		ruin func(*unopened)
		all  bool
	}{
		"the named one is empty":            {func(u *unopened) { u.must(os.Remove(u.at(u.own, 1))) }, false},
		"the named one has a cut first one": {func(u *unopened) { u.write(u.at(u.own, 1), nil) }, false},
		"the named one has a damaged one":   {func(u *unopened) { u.flip(u.at(u.own, 1)) }, false},
		"the named one lacks its first":     {func(u *unopened) { u.must(os.Rename(u.at(u.own, 1), u.at(u.own, 2))) }, false},
		"a later one lacks its first": {func(u *unopened) {
			u.write(u.at(later(u), 2), ownFrame(u.t, later(u), 2))
			u.must(os.Remove(u.at(later(u), 1)))
		}, false},
		"a later one lacks all of its":       {func(u *unopened) { u.must(os.Remove(u.at(later(u), 1))) }, true},
		"a later one has a cut first behind": {func(u *unopened) { u.write(u.at(later(u), 1), nil) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUnopened(t)
			u.onlyOpened()
			raw, err := record.EncodeNormal(receiver.OpeningOf(later(u), record.Launch{Node: id(2), Incarnation: id(22)}, trimLimits))
			u.must(err)
			u.write(u.at(later(u), 1), raw)
			x.ruin(u)
			u.c.journals.cuts.Store(true)
			if d := u.looksUnder(underSuccessor(u)); d.all() != x.all {
				t.Errorf("%t: %v", d.all(), d.doubt())
			}
		})
	}
}
