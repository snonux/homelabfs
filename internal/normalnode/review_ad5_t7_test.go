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

// Finding 1, cured. A survey that was made for another authority over the same disks has no slot
// and no block. It names its authority now, so Build does not take it for an empty history.
func TestReviewT7SurveyOfAnotherAuthorityIsAnEmptyHistory(t *testing.T) {
	w, disks, k := endedHistory(t, 940)
	other, err := reviewInput(w, disks, w.nextAuthority(false))
	if err != nil {
		t.Fatal(err)
	}
	if d := selection.Select(other.Survey); !d.Ready() || len(d.Cut) != 0 {
		t.Fatalf("the survey itself shows it: %+v", d)
	}
	unnamed, fewer := w.input(disks, nil), w.input(disks, k)
	built(t, unnamed)
	built(t, fewer)
	unnamed.Survey.Authority = record.Hash{}
	fewer.Survey.Admitted = fewer.Survey.Admitted[1:]
	for what, in := range map[string]nextview.Input{"of another authority": other, "of no authority": unnamed, "of fewer nodes": fewer} {
		if v, err := nextview.Build(t.Context(), in); v != nil || !errors.Is(err, fsapi.Stale) {
			t.Errorf("a survey %s: %v", what, err)
		}
	}
}

// Finding 3, cured. B and C can know different IDs, and the digest says so. The part of it that
// has the slots and the files stays the same then, and with the union of both they agree.
func TestReviewT7DigestDoesNotSeeTheLedger(t *testing.T) {
	w, disks, k := endedHistory(t, 941)
	in := w.input(disks, k)
	whole := built(t, in)
	more := *k // as logicalview.Unstage leaves it at A: an ID that no slot has
	more.State.Identities = append(slices.Clone(k.State.Identities), logicalview.RecoveryIdentity{ID: fsapi.UUID{0xff, 1}, State: 3})
	v := built(t, w.input(disks, &more))
	history, ledger := v.Parts()
	same, other := whole.Parts()
	if v.Digest() == whole.Digest() || history != same || ledger == other {
		t.Fatalf("%d and %d retired IDs", len(whole.Inherited().Identities), len(v.Inherited().Identities))
	}
	atB, err := whole.Unite(history, v.Inherited(), in.Limits)
	if err != nil {
		t.Fatal(err)
	}
	atC, err := v.Unite(same, whole.Inherited(), in.Limits)
	if err != nil {
		t.Fatal(err)
	}
	if atB.Digest() != atC.Digest() || !reflect.DeepEqual(atB.Inherited(), v.Inherited()) || whole.Digest() == atB.Digest() {
		t.Error("the union is not the larger ledger, or the view that it began with changed")
	}
	w.succeeds(atB, in)

	if _, err := whole.Unite(record.Hash{1}, v.Inherited(), in.Limits); !errors.Is(err, fsapi.Stale) {
		t.Errorf("another history: %v", err)
	}
	stolen := v.Inherited()
	stolen.Allocations = slices.Clone(stolen.Allocations)
	stolen.Allocations[0].Claim = fsapi.UUID{0xff, 1}
	if _, err := whole.Unite(history, stolen, in.Limits); !errors.Is(err, fsapi.Stale) {
		t.Errorf("an object with two makers: %v", err)
	}
	small := in.Limits
	small.Ledger = len(whole.Inherited().Identities)
	if _, err := whole.Unite(history, v.Inherited(), small); !errors.Is(err, fsapi.NoSpace) {
		t.Errorf("more than the ledger holds: %v", err)
	}
}

// Finding 3, the other half, cured: a checkpoint without an object that a grant of the disks
// made, or with another maker of it, is of another history.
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
	whole := w.newest().whole
	disks := w.surveyed()
	built(t, w.input(disks, &whole))
	of := func(a logicalview.RecoveryAllocation) bool { return a.Object == file }
	for what, edit := range map[string]func(*logicalview.RecoveryState){
		"the object is not there": func(s *logicalview.RecoveryState) {
			s.Used = slices.DeleteFunc(slices.Clone(s.Used), func(o fsapi.ObjectID) bool { return o == file })
			s.Allocations = slices.DeleteFunc(slices.Clone(s.Allocations), of)
		},
		"nobody made it": func(s *logicalview.RecoveryState) {
			s.Allocations = slices.DeleteFunc(slices.Clone(s.Allocations), of)
		},
		"another one made it": func(s *logicalview.RecoveryState) {
			s.Allocations = slices.Clone(s.Allocations)
			i := slices.IndexFunc(s.Allocations, of)
			s.Allocations[i].Claim = s.Allocations[(i+1)%len(s.Allocations)].Claim
		},
	} {
		k := whole
		edit(&k.State)
		if v, err := nextview.Build(t.Context(), w.input(disks, &k)); v != nil || !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), "its object") {
			t.Errorf("%s: %v", what, err)
		}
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

// Finding 5, cured. A C that came back declines the grant that its earlier launch left open
// (record.Adoption). Without A's seal that stays a contradiction. With it, it is a choice like
// any other: TestSuccessorViewOfADeclineAfterARestart has the real frames.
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
		t.Errorf("without a seal: %v", blocks)
	}
}
