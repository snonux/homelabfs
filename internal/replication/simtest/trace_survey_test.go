package simtest

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The adapter from journals to sealed reports selects the same cut as the simulation's own
// survey, from the frames of real origin sources (ad5 T4): the same outcome of each slot,
// though the adapter also reads A's selections. With the end of an origin cut
// off, a copy on another disk keeps it from selecting.
func TestSurveyReportsSelectTheSameCut(t *testing.T) {
	t.Parallel()
	for _, class := range []string{"staged", "decline", "pending", "b1", "published", "result", "replied"} {
		t.Run(class, func(t *testing.T) {
			t.Parallel()
			for _, seed := range []uint64{1, 2, 3} {
				tw := NewTransition(New(t, seed), class, transition.TriggerSequencer)
				want, err := tw.Select()
				if err != nil || !want.Ready() {
					t.Fatalf("seed %d: %v %+v", seed, err, want.Blocks)
				}
				if got := surveyCut(tw, NodeA, 0); !slices.EqualFunc(got.Cut, want.Cut, func(a, b selection.Slot) bool {
					return a.Serial == b.Serial && a.Grant == b.Grant && a.Outcome == b.Outcome && (a.Choice == nil) == (b.Choice == nil)
				}) {
					t.Fatalf("seed %d:\ngot  %+v %+v\nwant %+v", seed, got.Cut, got.Blocks, want.Cut)
				}
				if got := surveyCut(tw, NodeC, 1); got.Ready() || !got.Quarantined() {
					t.Fatalf("seed %d: C's end is cut off, B has it: %+v", seed, got)
				}
			}
		})
	}
}

// surveyCut seals every disk and decides. B has a copy of short's journal, and short itself
// is without its last frames.
func surveyCut(tw *TransitionWorld, short Node, without int) selection.Decision {
	tw.T.Helper()
	hash, err := record.NormalAuthorityHash(tw.Authority)
	if err != nil {
		tw.fatal("%v", err)
	}
	a := survey.Attempt{Authority: tw.Authority, Promise: record.TransitionPromise{Transition: tw.Attempt, PredecessorAuthority: hash, RegistryRevision: 9, Epoch: 9, Term: 1}}
	journal := func(n Node) survey.Journal {
		raws := tw.A.Ledger.Frames()[:tw.A.Ledger.Durable()]
		if n != NodeA {
			var err error
			if raws, _, err = tw.rawFrames(n); err != nil {
				tw.fatal("frames %s: %v", n, err)
			}
		}
		if len(raws) == 0 {
			tw.fatal("%s has no frame", n)
		}
		ref, err := record.NormalReference(raws[0])
		if err != nil {
			tw.fatal("%v", err)
		}
		return survey.Journal{Stream: ref.Stream, Frames: raws}
	}
	var reports []survey.Report
	for _, n := range []Node{NodeA, NodeB, NodeC, NodeD, NodeE} {
		d := survey.Disk{Reporter: tw.Launch(n), Lifetimes: []record.Launch{tw.Launch(n)}}
		if n == NodeB {
			d.Journals = []survey.Journal{journal(short)}
		} else {
			j := journal(n)
			if n == short {
				j.Frames = j.Frames[:len(j.Frames)-without]
			}
			d.Journals = []survey.Journal{j}
		}
		r, err := survey.Seal(tw.Authority, a.Promise, d)
		if err != nil || r.Disk.Unread != "" {
			tw.fatal("seal %s: %v %s", n, err, r.Disk.Unread)
		}
		reports = append(reports, r)
	}
	d, err := survey.Decide(a, reports)
	if err != nil {
		tw.fatal("%v", err)
	}
	return d
}
