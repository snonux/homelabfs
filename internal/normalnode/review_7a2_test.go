package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/transport"
)

// B's roles can have accepted steps of A's own work and have none of it for their set: a slot whose choice never came, or all of
// it below an agreed start. The ledger says that this memory is lost, and an empty set must not take that back.
func TestReview7aAnEmptySetIsNoWordThatBAcceptedNothing(t *testing.T) {
	for name, do := range map[string]func(k *keeping){
		"a slot that B prepared, and whose COMMIT did not come": func(k *keeping) {
			b := k.nodes[roleB].launch.Node
			k.net.lose.set(func(f transport.Frame) bool {
				ref, err := record.NormalReference(f.Body)
				return f.Kind == transport.Data && f.Destination == b && err == nil && ref.Kind == record.NormalChoiceKind
			})
			k.own("own")
			k.net.lose.set(nil)
		},
		"a transaction that B forgot below a start": func(k *keeping) {
			if !k.work(1) {
				k.t.Fatal("dark")
			}
			p := k.partner()
			_ = p.Locked(k.t.Context(), func() error { p.Phases().Forget(1 << 30); return nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKeeping(t, 9350, 0, false)
			do(k)
			b := k.nodes[roleB]
			ledger := partnerLedger{streamLedger{k.journals(), k.old, b.launch.Node, b.r.roles.cfg.Journal}, &b.r.roles.partners}
			_, ram, err := ledger.Preserve(t.Context())
			if err != nil || ram != participant.RAMLost {
				t.Fatalf("the ledger says %v, %v", ram, err)
			}
			r := k.report() // begins with the word of the ledger
			if r.kept.next.Of != 0 {
				t.Fatalf("the set has %d frames", r.kept.next.Of)
			}
			out, err := r.seal(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ofA := survey.Journal{} // what C got of A's journal before A was lost
			js := k.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals)
			for stream, j := range js.open {
				ofA.Stream = stream
				if _, err := j.EachBack(t.Context(), func(raw []byte, _ record.NormalRef) (bool, error) {
					ofA.Frames = append(ofA.Frames, raw)
					return true, nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			slices.Reverse(ofA.Frames)
			ofC, gone := k.nodes[roleC].launch, k.old.Sequencer
			other, err := survey.Seal(k.old, k.promise, survey.Disk{Reporter: ofC, Lifetimes: []record.Launch{ofC}, LostRAM: true, Journals: []survey.Journal{ofA}})
			if err != nil {
				t.Fatal(err)
			}
			a := survey.Attempt{Authority: k.old, Promise: k.promise, Excluded: []record.Launch{gone}}
			proven, err := survey.LostSequencer(a, []record.Launch{gone}, slices.Concat(out.Set.Records, other.Records))
			if !errors.Is(err, survey.ErrOwnWrites) {
				a.Equivalents = proven
				d, derr := survey.Decide(a, []survey.Report{out.Report, other})
				t.Errorf("S4 has it proven that B accepted no step of A's own work: %+v, %v; the choice is quarantined %v, %v", proven, err, d.Quarantined(), derr)
			}
		})
	}
}

// The time of the asker ends within an append of the set. The next ask goes on with it: the memory is still there, and a new start
// would lose it for good.
func TestReview7aAnAskThatEndsWithinTheSetLosesNothing(t *testing.T) {
	k := newKeeping(t, 9360, 1, true)
	r := k.report()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p, n := k.power[roleB], 0
	p.mu.Lock()
	p.each = func(int) {
		if n++; r.kept.next.Place == 3 {
			cancel()
		}
	}
	p.mu.Unlock()
	if _, err := r.seal(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v after %d syncs", err, n)
	}
	p.mu.Lock()
	p.each = nil
	p.mu.Unlock()
	if at := r.kept.next.Place; at < 3 || at > r.kept.next.Of {
		t.Fatalf("it ended at place %d of %d", at, r.kept.next.Of)
	}
	again := k.report()
	if _, err := again.seal(t.Context()); err != nil {
		t.Fatalf("the next ask, with B alive and all of its memory: %v", err)
	}
	if _, whole := k.kept(again); !whole {
		t.Fatal("no whole set")
	}
}
