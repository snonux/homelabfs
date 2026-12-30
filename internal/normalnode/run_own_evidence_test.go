package normalnode

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Tests of origintxn.Recover over own writes with evidence that no node makes (Y1 of the
// review of slice 3a): the frames are those of a real own write, and the test changes one.

// ownEvidence is what the recovery on A is given for the successor, with the reading of own
// writes on, as the node builds it from the sealed disks and B's seal.
func (w *powerWorld) ownEvidence() origintxn.RecoverInput {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	a := w.nodes[roleA].r.roles
	_, _, baseline, err := a.captured(w.t.Context(), e.Predecessors[0])
	if err != nil {
		w.t.Fatal(err)
	}
	a.cfg.runs.ownWrites = true
	defer func() { a.cfg.runs.ownWrites = false }()
	in, _, _, err := a.runInput(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e, baseline, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	in.OwnWrites = true
	return in
}

// forged replaces, in the journal of node, the first frame that edit changes by the frame
// with that change, at the same place of the stream. It reports whether there was one.
func forged(t *testing.T, in *origintxn.RecoverInput, node record.UUID, edit func(*record.NormalRecord) bool) bool {
	t.Helper()
	for j := range in.Journals {
		if in.Journals[j].Node != node {
			continue
		}
		frames := append([][]byte(nil), in.Journals[j].Frames...)
		for i, raw := range frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if !edit(&r) {
				continue
			}
			if frames[i], err = record.EncodeNormal(r); err != nil {
				t.Fatal(err)
			}
			in.Journals[j].Frames = frames
			return true
		}
	}
	return false
}

// answeredOwn is a world in which one own write of A was answered, and then A lost its
// power while B lived on and sealed what it held.
func answeredOwn(t *testing.T, seed uint64) (w *powerWorld, write ownWrite, oldA record.UUID) {
	t.Helper()
	w = newPowerWorld(t, seed, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	write, _ = w.own("own")
	if err := w.accepted(write); err != nil {
		t.Fatal(err)
	}
	oldA = w.nodes[roleA].launch.Node
	w.cut(false)
	return w, write, oldA
}

// Two different choices for one grant: A's journal says DECLINE where B's seal has the
// COMMIT that B accepted. The recovery is refused as a contradiction, and nothing is taken
// as clean (part 9 of the transactions, item 2). Unchanged it reads the write as COMMIT.
func TestTwoChoicesForOneOwnGrantAreRefused(t *testing.T) {
	w, write, oldA := answeredOwn(t, 141)
	in := w.ownEvidence()
	r, err := origintxn.Recover(in)
	if err != nil || len(r.OwnWrites()) != 1 || !r.OwnWrites()[0].Commit {
		t.Fatalf("unchanged: %v", err)
	}
	if !forged(t, &in, oldA, func(r *record.NormalRecord) bool {
		c, ok := r.Payload.(record.OriginChoice)
		if !ok || c.Grant != write.grant {
			return false
		}
		c.Choice, c.Prepared = 2, nil
		r.Payload = c
		return true
	}) {
		t.Fatal("A's journal has no choice of the own write")
	}
	if _, err := origintxn.Recover(in); !errors.Is(err, origintxn.ErrContradiction) {
		t.Fatalf("a DECLINE in A's journal against the COMMIT in B's seal: %v", err)
	}
}

// A result of the own write that names a slot of another authority, one that was never
// installed: the recovery is refused as a contradiction, and reads no write from it.
func TestAResultOfAnotherAuthorityIsRefused(t *testing.T) {
	w, write, oldA := answeredOwn(t, 143)
	in := w.ownEvidence()
	if !forged(t, &in, oldA, func(r *record.NormalRecord) bool {
		p, ok := r.Payload.(record.NormalResult)
		if !ok || p.Grant != write.grant {
			return false
		}
		p.Selected.Slot.Authority[0] ^= 1
		r.Payload = p
		return true
	}) {
		t.Fatal("A's journal has no result of the own write")
	}
	if _, err := origintxn.Recover(in); !errors.Is(err, origintxn.ErrContradiction) {
		t.Fatalf("a result of a slot of an authority that was never installed: %v", err)
	}
}

// Own writes under two authorities one behind the other. The first is answered, A loses its
// power, and the successor begins over it. Under the successor a second own write is
// answered, and A loses its power again. The recovery reads both, each under its authority
// and in that order, a second recovery reads the same, and the next successor shows both.
func TestOwnWritesUnderTwoAuthoritiesAreReadInTheirOrder(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			w := newPowerWorld(t, 145, vfs.Lose)
			if !w.begin() || !w.work(1) {
				t.Fatal("dark")
			}
			on := func() {
				for _, n := range w.nodes {
					n.r.roles.cfg.runs.ownWrites = true
				}
			}
			first, _ := w.own("first")
			if s := first.told(); !effect(s) {
				t.Fatalf("the first write: %+v", s)
			}
			w.cut(both)
			on()
			if !w.begin() {
				t.Fatal("the first successor does not begin")
			}
			second, _ := w.own("second")
			if s := second.told(); !effect(s) {
				t.Fatalf("the second write, under the successor: %+v", s)
			}
			w.cut(both)
			in := w.ownEvidence()
			say := ""
			for range 2 {
				r, err := origintxn.Recover(in)
				if err != nil {
					t.Fatal(err)
				}
				own := r.OwnWrites()
				if len(own) != 2 || own[0].Operation != first.operation || own[1].Operation != second.operation || own[0].Authority == own[1].Authority || !own[0].Commit || !own[1].Commit {
					t.Fatalf("the recovery reads %+v", own)
				}
				if e := r.Effects(); len(e) < 2 || e[len(e)-1].Own == nil || e[len(e)-1].Own.Operation != second.operation {
					t.Fatalf("the last effect is not the second write: %+v", e[len(e)-1])
				}
				now := fmt.Sprint(r.Baseline(), own[0].Grant, own[1].Grant)
				if say != "" && say != now {
					t.Fatal("a second recovery from the same evidence reads another history")
				}
				say = now
			}
			on()
			if !w.begin() || !w.shows("first") || !w.shows("second") {
				t.Fatalf("the next successor shows the first: %v, the second: %v", w.shows("first"), w.shows("second"))
			}
		})
	}
}

// Y2 of the review of slice 3a: two own writes that go A's whole way (the hand-over, B's
// acceptances, the certificate). The first is answered; A's power goes at each sync of the
// second, alone or with B. Behind every cut the first write was answered, so each cut is one
// behind an answer: the recovery reads it as COMMIT with its result, and the second behind
// it if it was chosen; an answered second is read as COMMIT too. The successor shows what
// was read as COMMIT and nothing else.
func TestTheRecoveryReadsTwoOwnWritesAtEachPowerCut(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			two := 0
			for at := 1; ; at++ {
				w := newPowerWorld(t, 221, vfs.Lose)
				if !w.begin() || !w.work(1) {
					t.Fatal("dark")
				}
				first := w.asks("first")
				if s := first.status(); !effect(s) {
					t.Fatalf("the first write was not answered: %+v", s)
				}
				p := w.power[roleA]
				p.mu.Lock()
				p.at = p.syncs + at
				p.mu.Unlock()
				second := w.asks("second")
				cut := w.dark()
				answered := effect(second.status())
				w.net.lose.set(nil)
				w.cut(both)
				own, none := w.readOwnWrites()
				if none || len(own) > 2 || own[0].Operation != first.operation || !own[0].Commit || own[0].Result == nil {
					t.Fatalf("cut %d: the recovery reads %+v", at, own)
				}
				if len(own) == 2 {
					two++
					if own[1].Operation != second.operation || own[1].Serial <= own[0].Serial || own[1].Grant == own[0].Grant {
						t.Fatalf("cut %d: the second write is read as %+v behind %+v", at, own[1], own[0])
					}
				}
				if answered && (len(own) != 2 || !own[1].Commit || own[1].Result == nil) {
					t.Fatalf("cut %d: the second write was answered, and the recovery reads %+v", at, own)
				}
				for _, n := range w.nodes {
					n.r.roles.cfg.runs.ownWrites = true
				}
				if !w.begin() || !w.shows("first") || w.shows("second") != (len(own) == 2 && own[1].Commit) {
					t.Fatalf("cut %d: the successor shows the first: %v, the second: %v; read %+v", at, w.shows("first"), w.shows("second"), own)
				}
				if !cut {
					if at < 5 || two == 0 {
						t.Fatalf("%d cuts, behind %d of them the second write is read", at, two)
					}
					t.Logf("%d cuts behind an answered write; behind %d of them the second write is read too", at-1, two)
					return
				}
			}
		})
	}
}
