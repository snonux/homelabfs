package normalnode

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// Independent review of task ad5, T7 (docs/reviews/REVIEW-ad5-t7.md). A test that names a
// finding holds what the code does today, and the cure turns it round.

// reviewInput is w.input for disks that need not be all of them, and without a stop at a
// report that does not count: what then follows is the question. An error is one of Seal.
func reviewInput(w *lastWorld, disks []survey.Disk, old record.NormalAuthority) (nextview.Input, error) {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		w.t.Fatal(err)
	}
	cfg := w.nodes[roleA].r.roles.cfg
	files, _, err := cfg.Committed.(AuthorityCommitted).BaselineFor(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	in := nextview.Input{Old: w.authority, NamelessEnd: cfg.NamelessEnd, Limits: cfg.Limits, Empty: &files, Verifier: allowChecks{}}
	a := survey.Attempt{Authority: old, Promise: record.TransitionPromise{PredecessorAuthority: hash}}
	var reports []survey.Report
	for _, d := range disks {
		r, err := survey.Seal(old, a.Promise, d)
		if err != nil {
			return in, err
		}
		reports = append(reports, r)
	}
	if in.Survey, err = survey.InputOf(a, reports); err != nil {
		return in, err
	}
	in.Grants, err = nextview.FromDisks(disks)
	return in, err
}

// Finding 1. The survey names no authority, so one that was made for another authority over the
// same disks is taken: no slot is in it, nothing blocks, and Build says that nothing was ever
// written, with the right old authority in the digest.
func TestReviewT7SurveyOfAnotherAuthorityIsAnEmptyHistory(t *testing.T) {
	w, disks, _ := endedHistory(t, 940)
	in, err := reviewInput(w, disks, w.nextAuthority(false))
	if err != nil {
		t.Fatal(err)
	}
	v, err := nextview.Build(t.Context(), in)
	if err != nil {
		t.Fatalf("cured: %v", err)
	}
	if through, _ := v.Through(); through != 0 || len(contents(v.Inherited().Files)) != 0 {
		t.Fatalf("slot %d", through)
	}
}

// Finding 3. The digest is what B and C compare. It has the files and the last grant, and
// nothing of the ledger: one node can know fewer IDs or objects than the other.
func TestReviewT7DigestDoesNotSeeTheLedger(t *testing.T) {
	w, disks, k := endedHistory(t, 941)
	whole := built(t, w.input(disks, k))
	more := *k // as logicalview.Unstage leaves it at A: an ID that no slot has
	more.State.Identities = append(slices.Clone(k.State.Identities), logicalview.RecoveryIdentity{ID: fsapi.UUID{0xff, 1}, State: 3})
	if v := built(t, w.input(disks, &more)); v.Digest() != whole.Digest() || len(v.Inherited().Identities) == len(whole.Inherited().Identities) {
		t.Errorf("cured: %d and %d retired IDs", len(whole.Inherited().Identities), len(v.Inherited().Identities))
	}
}

// Finding 3, the other half: a checkpoint without an object that a grant of the disks names.
func TestReviewT7CheckpointThatForgotAnObject(t *testing.T) {
	w := newLastWorld(t, 942, namelessEnd)
	w.more(1)
	file := w.done(roleB, fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(roleB), Name: "gone", Mode: 0o644, Flags: clientFlags}).Attr.Object
	w.ledger = append(w.ledger, w.claims()[len(w.claims())-1])
	if r := w.done(roleB, unlinkOf(w.rootOf(roleB), "gone")); r.Code != fsapi.OK {
		t.Fatal(r.Code)
	}
	w.ledger = append(w.ledger, w.claims()[len(w.claims())-1])
	w.mustPass(w.p)
	w.net.settle()
	if err := w.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	k := w.newest().whole
	disks := w.surveyed()
	whole := built(t, w.input(disks, &k))
	k.State.Used = slices.DeleteFunc(slices.Clone(k.State.Used), func(o fsapi.ObjectID) bool { return o == file })
	k.State.Allocations = slices.DeleteFunc(slices.Clone(k.State.Allocations), func(a logicalview.RecoveryAllocation) bool { return a.Object == file })
	v, err := nextview.Build(t.Context(), w.input(disks, &k))
	if err != nil || slices.Contains(v.Inherited().Used, file) || v.Digest() != whole.Digest() {
		t.Errorf("cured: %v", err)
	}
}

// Two nodes and two runs give the same in everything, not only in the digest.
func TestReviewT7TwoBuildsAreEqual(t *testing.T) {
	bothEnds(t, func(t *testing.T, edit ...func(*RoleConfig)) {
		w := newLastWorld(t, 943, edit...)
		w.diesAt(0)
		w.works(12)
		disks := w.surveyed()
		first := built(t, w.input(disks, nil)).Inherited()
		for i := range 12 {
			slices.Reverse(disks[i%2:])
			if again := built(t, w.input(disks, nil)).Inherited(); !reflect.DeepEqual(first, again) {
				t.Fatalf("run %d has another view", i)
			}
		}
		image, _ := w.image()
		if mine := first.Files.Image; !reflect.DeepEqual(image.Objects, mine.Objects) || !reflect.DeepEqual(image.Entries, mine.Entries) || !reflect.DeepEqual(image.Payloads, mine.Payloads) {
			t.Errorf("A shows %+v, and the successor has %+v", image.Entries, mine.Entries)
		}
	})
}

// neverLess wants a view that has all that a client was told, or none at all.
func (w *lastWorld) neverLess(what string, in nextview.Input, err error) (hasView bool) {
	w.t.Helper()
	if err != nil {
		return false
	}
	v, err := nextview.Build(w.t.Context(), in)
	if err != nil {
		return false
	}
	files := contents(v.Inherited().Files)
	for _, u := range w.users {
		mine := map[string]string{}
		for name, data := range files {
			if name[:1] == roleNames[u.role][:1] {
				mine[name] = data
			}
		}
		if !sameFiles(mine, u.files) && (u.doubt == nil || !sameFiles(mine, u.doubt)) {
			w.t.Errorf("%s: the client at %s was told %v (in doubt %v), and the view has %v", what, roleNames[u.role], u.files, u.doubt, mine)
		}
	}
	return true
}

// A is dead at many points, and its disk is gone, empty, or has lost any one journal, or the
// end of any one, down to nothing. So have B's and C's in turn. There is a view with every
// acknowledged write, or no view.
func TestReviewT7LostDisksAndJournals(t *testing.T) {
	views, holds, emptyA, goneA := 0, 0, 0, 0
	for seed := uint64(1); seed <= 14; seed++ {
		w := newLastWorld(t, 950+seed)
		w.diesAt(int64(seed * 9))
		w.works(5)
		disks := w.surveyed()
		try := func(what string, disks []survey.Disk) bool {
			in, err := reviewInput(w, disks, w.authority)
			ok := w.neverLess(fmt.Sprintf("seed %d, %s", seed, what), in, err)
			if ok {
				views++
			} else {
				holds++
			}
			return ok
		}
		if !try("whole", disks) {
			t.Fatal("no view of whole disks")
		}
		if try("A is gone", disks[1:]) {
			goneA++
		}
		for i := range disks {
			with := func(j []survey.Journal) []survey.Disk {
				out := slices.Clone(disks)
				out[i].Journals = j
				return out
			}
			if try(fmt.Sprintf("disk %d is empty", i), with(nil)) && i == 0 {
				emptyA++
			}
			for n, j := range disks[i].Journals {
				for cut := range j.Frames {
					less := slices.Clone(disks[i].Journals)
					less[n].Frames = j.Frames[:cut]
					try(fmt.Sprintf("disk %d, journal %d of node %x ends at %d of %d", i, n, j.Stream.Origin[:2], cut, len(j.Frames)), with(less))
					if cut > 0 && cut%5 == 0 {
						less = slices.Clone(disks[i].Journals)
						less[n].Frames = j.Frames[cut:]
						try(fmt.Sprintf("disk %d, journal %d begins behind %d", i, n, cut), with(less))
					}
				}
			}
		}
	}
	if views < 100 || holds < 100 || goneA != 0 {
		t.Error("too few of one kind, or a view without A's disk")
	}
	t.Logf("%d views, %d holds; a view without A's disk: %d, with an empty one: %d", views, holds, goneA, emptyA)
}

// Finding 2, cured. The report of a node listed three frames for each write that it began, and its record takes 4096: the
// 1366th write was one too many. It lists none of them now, and the slots that a plan lets through all fit. What a
// report does not take otherwise, the plan names (BlockReport).
// The frames are those of one real write, again and again under the next numbers.
func TestReviewT7ReportHasRoomForEveryWrite(t *testing.T) {
	w, disks, _ := endedHistory(t, 945)
	hash, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	d := disks[roleC]
	own := slices.IndexFunc(d.Journals, func(j survey.Journal) bool { return j.Stream.Origin == d.Reporter.Node })
	var write []record.NormalRecord
	for _, raw := range d.Journals[own].Frames {
		f, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		switch f.Payload.(type) {
		case record.OriginFragment, record.OriginChoice, record.NormalResult:
			write = append(write, f)
		}
		if len(write) == 3 {
			break
		}
	}
	report := func(writes int) error {
		j := survey.Journal{Stream: d.Journals[own].Stream}
		for i := range 3 * writes {
			f := write[i%3]
			f.Sequence = uint64(i + 1)
			raw, err := record.EncodeNormal(f)
			if err != nil {
				t.Fatal(err)
			}
			j.Frames = append(j.Frames, raw)
		}
		_, err := survey.Seal(w.authority, record.TransitionPromise{PredecessorAuthority: hash}, survey.Disk{Reporter: d.Reporter, Lifetimes: d.Lifetimes, Journals: []survey.Journal{j}})
		return err
	}
	for _, writes := range []int{1365, 1366, planSlots + 1, 3 * planSlots} {
		if err := report(writes); err != nil {
			t.Errorf("%d writes: %v", writes, err)
		}
	}
}

// Finding 6. A checkpoint as the base takes away no need for the journals: each has to be
// there from its first frame, also below the checkpoint.
func TestReviewT7CheckpointDoesNotReplaceAJournal(t *testing.T) {
	w, disks, k := endedHistory(t, 946)
	in := w.input(disks, k)
	built(t, in)
	for i := range disks {
		for n := range disks[i].Journals {
			disks[i].Journals[n].Frames = disks[i].Journals[n].Frames[1:]
		}
	}
	if _, err := nextview.Build(t.Context(), w.input(disks, k)); !errors.Is(err, nextview.ErrNotSelected) {
		t.Errorf("cured: %v", err)
	}
}

// Finding 5. A C that came back declines the grant that its earlier launch left open
// (record.Adoption, merged beside T7). That is no contradiction, but the selection takes it
// for one, and then no later slot can be taken over either.
func TestReviewT7DeclineOfAReturnedOrigin(t *testing.T) {
	w, disks, _ := endedHistory(t, 944)
	in := w.input(disks, nil)
	last := in.Survey.Grants[len(in.Survey.Grants)-1]
	for _, g := range in.Survey.Grants {
		if g.Serial > last.Serial {
			last = g
		}
	}
	of := func(ref record.NormalRef) bool { return ref == last.Ref }
	next := record.Launch{Node: last.Origin.Node, Incarnation: id(77)}
	in.Survey.Selections = slices.DeleteFunc(slices.Clone(in.Survey.Selections), func(s selection.Selection) bool { return of(s.Grant) })
	in.Survey.Results = slices.DeleteFunc(slices.Clone(in.Survey.Results), func(r selection.Result) bool { return of(r.Grant) })
	in.Survey.Choices = slices.Clone(in.Survey.Choices)
	for i, c := range in.Survey.Choices {
		if of(c.Grant) {
			c.Ref.Creator, c.Commit = next, false
			in.Survey.Choices[i] = c
		}
	}
	blocks := selection.Select(in.Survey).Blocks
	if !slices.ContainsFunc(blocks, func(b selection.Block) bool {
		return b.Reason == selection.ReasonContradiction && strings.Contains(b.Detail, "choice created by another launch")
	}) {
		t.Errorf("cured: %v", blocks)
	}
}
