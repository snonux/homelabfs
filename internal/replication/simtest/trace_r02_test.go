package simtest

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

// R02 (SN03; Simulation.md "R02: kill before local sync, after one branch,
// after a lost reply"). Implemented cells: a2 (Lose), remote b1, c1 with rotation and
// in the CC cell, c3 and c4 with rotation. The other cells are reported owed
// in the spec section.

// r02Origin rotates the remote origin of the class's call with the seed.
func r02Origin(seed uint64) Node { return []Node{NodeC, NodeD, NodeE}[seed%3] }

// r02Prefix runs step 1: one replied write from another origin, a read, and
// the oracle on the prefix.
func r02Prefix(t *testing.T, w *World, o Node) {
	t.Helper()
	other := []Node{NodeC, NodeD, NodeE}[(int(o)-int(NodeC)+1)%3]
	p := w.Submit(other, "prefix", write("f", 0, "PP"))
	w.Run()
	if state(w, p) != origin.Replied {
		t.Fatalf("prefix not replied: %v", state(w, p))
	}
	w.History.Read("prefix")
	linearizable(t, w)
}

// noEarlySuccess is the R02 harness assertion for a remote origin (M = A):
// a call has no success reply unless its origin holds a durable COMMIT for
// the call's own grant, M = A accepted that COMMIT and A published the
// slot. It checks only calls with a success reply; tests that expect no
// reply at all assert that directly.
func noEarlySuccess(t *testing.T, w *World, c *Call) {
	t.Helper()
	r := w.History.Reply(c)
	if r == nil || r.Status != "committed" {
		return
	}
	grant := w.A.grantOf(c.ID)
	committed := false
	for _, f := range w.O[c.Node].Frames() {
		if ch, ok := f.(record.OriginChoice); ok && ch.Grant == grant && ch.Choice == 1 {
			committed = true
		}
	}
	published := false
	for _, p := range w.A.Published {
		published = published || p.Grant == grant && !p.NoEffect
	}
	if !committed || !w.A.acceptedCommit(grant) || !published {
		t.Fatalf("early success for %s: durable COMMIT %v, accepted %v, published %v", c.Attempt, committed, w.A.acceptedCommit(grant), published)
	}
}

// acceptedCommit reports whether M = A created a COMMIT acceptance for the
// grant (installed in A's ledger).
func (s *Sequencer) acceptedCommit(grant record.NormalRef) bool {
	for _, raw := range s.Ledger.Frames() {
		r, err := record.DecodeNormal(raw)
		if a, ok := r.Payload.(record.MemoryAcceptance); err == nil && ok && a.Grant == grant && a.Phase == 2 {
			return true
		}
	}
	return false
}

// TestR02A2OriginCrashInsideCommitSync: a remote origin O with a durably
// staged grant fails its COMMIT sync (Lose: nothing became durable, nothing
// was sent) and crashes; A stays up. O's successor runs the real R19 restart
// machine against A's continuous ledger to SERVING: the slot classifies
// staged, the successor appends a DECLINE, A durably seals the old lifetime
// and expects only the successor. No reply was ever a success. A's adoption
// of the successor's DECLINE is owed (memory and sequencer accept a choice
// only from the grant's own launch, recovery/doc.go:79-81): the slot stays
// outstanding and the history, with the call pending, is linearizable.
func TestR02A2OriginCrashInsideCommitSync(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewRotated(t, seed, rot)
		o := r02Origin(seed)
		r02Prefix(t, w, o)
		w.Bus.Fault(hold(to("PREPARED_ACCEPT", o)))
		c := w.Submit(o, "a2", write("f", 2, "QQ"))
		w.Run()
		if state(w, c) != origin.Staged {
			t.Fatalf("not staged: %v", state(w, c))
		}
		w.O[o].Source.Fail = true // the COMMIT sync fails: Lose
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		if st := state(w, c); st != origin.Uncertain || w.History.Reply(c) != nil {
			t.Fatalf("after the failed COMMIT sync: state %v reply %+v", st, w.History.Reply(c))
		}
		noEarlySuccess(t, w, c)
		old := w.Launch(o)
		w.Crash(o)
		w.Restart(o)
		r := w.RecoverOrigin(o, old)
		if r.Status.Phase != recovery.Serving || r.Status.Hold != recovery.Running {
			t.Fatalf("restart status %+v", r.Status)
		}
		requireDeclined(t, w, o, c, r)
		noEarlySuccess(t, w, c)
		final := w.History.Read("final")
		if got := content(final, w.File()); got != "PPcd" {
			t.Fatalf("final %q", got)
		}
		linearizable(t, w)
		caught(t, w, "early-success", func(tr *sim.ConcurrentTrace) {
			last := tr.Reads[len(tr.Reads)-1]
			tc := &tr.Calls[c.index]
			tc.Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin, Object: w.File(), Offset: 2, Count: 2}
			tc.Returned = last.Invoked - 1
		})
	})
}

// requireDeclined checks the R19 outcome of a2: the slot classified staged,
// exactly one durable choice for it on O's disk, a DECLINE by the successor,
// and A expecting only the successor.
func requireDeclined(t *testing.T, w *World, o Node, c *Call, r OriginRestart) {
	t.Helper()
	grant := w.A.grantOf(c.ID)
	if v, ok := r.Verdicts[grant]; !ok || v.Class != recovery.ClassStaged {
		t.Fatalf("verdict %+v, want staged", r.Verdicts[grant])
	}
	var choices []record.OriginChoice
	for _, f := range w.O[o].Frames() {
		if ch, ok := f.(record.OriginChoice); ok && ch.Grant == grant {
			choices = append(choices, ch)
		}
	}
	if len(choices) != 1 || choices[0].Choice != 2 {
		t.Fatalf("choices for the slot %+v, want one DECLINE", choices)
	}
	if got, ok := w.machines[NodeA].auth.Expected(w.machines[o].id); !ok || got != w.Launch(o) {
		t.Fatalf("A expects %v, want the successor %v", got, w.Launch(o))
	}
	if w.machines[NodeA].auth.Permitted(r.Old) != 0 {
		t.Fatal("old lifetime still permitted at A")
	}
}

// r02LostReplyRetry runs c1 on a world: the call's reply is lost, the
// client retries with the same request identity at the same origin, and the
// retry gets the first terminal result without a second slot.
func r02LostReplyRetry(t *testing.T, w *World, c *Call, wantOffset int64) *Call {
	t.Helper()
	w.LoseReply(c)
	w.Run()
	if state(w, c) != origin.Replied || w.History.Reply(c) != nil {
		t.Fatalf("lost reply: state %v reply %+v", state(w, c), w.History.Reply(c))
	}
	retry, err := w.Retry(c.Attempt+"-retry", c)
	if err != nil {
		t.Fatal(err)
	}
	r := w.History.Reply(retry)
	if r == nil || r.Status != "committed" || r.Offset != wantOffset || r.Count != int64(len(c.Intent.Data)) {
		t.Fatalf("retry reply %+v, want offset %d", r, wantOffset)
	}
	w.Run()
	if n := w.A.grantsFor(c.ID); n != 1 {
		t.Fatalf("%d grants for one request identity", n)
	}
	return retry
}

// TestR02C1LostReplySameOriginRetry is c1 with rotation: an append's reply
// is lost after A published it; the same-ID retry at the same origin returns
// the first result and appends nothing again. The duplicate-append negative
// (the retry granted as a fresh slot) is refuted by the oracle.
func TestR02C1LostReplySameOriginRetry(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewRotated(t, seed, rot)
		o := r02Origin(seed)
		c := w.Submit(o, "c1", Intent{Kind: "append", Name: "f", Data: []byte("AA")})
		r02LostReplyRetry(t, w, c, 4)
		if got := content(w.History.Read("final"), w.File()); got != "abcdAA" {
			t.Fatalf("final %q", got)
		}
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "duplicate-append", func(tr *sim.ConcurrentTrace) { setContent(tr, len(tr.Reads)-1, w.File(), "abcdAAAA") })
	})
}

// TestR02C1ConcurrentSameVolume is c1's CC cell (review D5): two origins
// append to f and both calls are invoked before either returns; one reply
// is lost and retried. The oracle must find one order inside the overlapping
// intervals that explains both replies, the retry and the read.
func TestR02C1ConcurrentSameVolume(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		o := r02Origin(w.Seed)
		peer := []Node{NodeC, NodeD, NodeE}[(int(o)-int(NodeC)+1)%3]
		c := w.Submit(o, "cc-lost", Intent{Kind: "append", Name: "f", Data: []byte("XX")})
		d := w.Submit(peer, "cc-peer", Intent{Kind: "append", Name: "f", Data: []byte("YY")})
		w.LoseReply(c)
		w.Run()
		if state(w, c) != origin.Replied || state(w, d) != origin.Replied {
			t.Fatalf("states %v %v", state(w, c), state(w, d))
		}
		offset := int64(4)
		if r := w.History.Reply(d); r.Offset == 4 {
			offset = 6
		}
		r02LostReplyRetry(t, w, c, offset)
		got := content(w.History.Read("final"), w.File())
		if len(got) != 8 {
			t.Fatalf("final %q", got)
		}
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "duplicate-append", func(tr *sim.ConcurrentTrace) { setContent(tr, len(tr.Reads)-1, w.File(), got+"XX") })
	})
}

// TestR02C3PublishedReplayAfterReconnect is c3 with rotation: PUBLISHED to
// O is lost, so O holds its durable result without replying; when O
// reconnects, A replays its exact original PUBLISHED (twice: replay is
// idempotent) and O replies the slot's result. This closes the liveness gap
// that TestTraceLostPublishedCurrentlyLeavesReplyUnknown records.
func TestR02C3PublishedReplayAfterReconnect(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewRotated(t, seed, rot)
		o := r02Origin(seed)
		log := w.LogPublications()
		w.Bus.Fault(dropFirst(to("published", o)))
		c := w.Submit(o, "c3", write("f", 0, "LL"))
		w.Run()
		if state(w, c) != origin.Resulted || w.History.Reply(c) != nil {
			t.Fatalf("lost PUBLISHED: state %v reply %+v", state(w, c), w.History.Reply(c))
		}
		w.History.Read("unreplied")
		for range 2 {
			if n := w.ReplayPublished(log, o); n != 1 {
				t.Fatalf("replayed %d PUBLISHED, want 1", n)
			}
			w.Run()
		}
		if r := w.History.Reply(c); state(w, c) != origin.Replied || r == nil || r.Offset != 0 || r.Count != 2 {
			t.Fatalf("after replay: state %v reply %+v", state(w, c), r)
		}
		if got := content(w.History.Read("final"), w.File()); got != "LLcd" {
			t.Fatalf("final %q", got)
		}
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "replied write rolled back", func(tr *sim.ConcurrentTrace) {
			last := len(tr.Reads) - 1
			setContent(tr, last, w.File(), BaselineData)
			tr.Reads[last].View.Cut = nil
		})
	})
}

// TestR02C4LostReplyThenSequencerCrash is c4 with rotation: the head slot's
// reply is lost (class replied) or its PUBLISHED is lost (class published),
// then A crashes and the RC13 controller serves the successor A'. The
// same-ID retry is answered at O from O's durable state, never re-executed:
// replied gives the first terminal result, published stays without a reply
// (A' has no runtime that could replay PUBLISHED; owed). The successor's
// cut holds the slot exactly once.
func TestR02C4LostReplyThenSequencerCrash(t *testing.T) {
	t.Parallel()
	for _, class := range []string{"replied", "published"} {
		t.Run(class, func(t *testing.T) {
			eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
				tw := NewTransition(NewRotated(t, seed, rot), class, transition.TriggerSequencer)
				tw.LoseReply(tw.Last)
				tw.Begin()
				s, err := tw.Drive(2)
				served(t, tw, s, err, 0)
				before, _ := tw.SuccessorRead("before-retry")
				retry, err := tw.Retry("last-retry", tw.Last)
				if err != nil {
					t.Fatal(err)
				}
				r := tw.History.Reply(retry)
				switch {
				case class == "replied" && (r == nil || r.Status != "committed" || r.Offset != 6 || r.Count != 2):
					t.Fatalf("retry reply %+v", r)
				case class == "published" && r != nil:
					t.Fatalf("retry replied without a PUBLISHED: %+v", r)
				}
				after, _ := tw.SuccessorRead("after-retry")
				if content(after, tw.File()) != content(before, tw.File()) {
					t.Fatalf("retry changed the successor: %q -> %q", content(before, tw.File()), content(after, tw.File()))
				}
				if got := tw.HistoryCheck(); len(got) != 0 {
					t.Fatalf("exactly once: %q", got)
				}
				linearizable(t, tw.World)
				caught(t, tw.World, "duplicate effect after the retry", func(tr *sim.ConcurrentTrace) {
					last := len(tr.Reads) - 1
					setContent(tr, last, tw.File(), content(tr.Reads[last].View, tw.File())+string(tw.Last.Intent.Data))
				})
			})
		})
	}
}

// TestR02RetryBeforeGrantIsRefused: a same-ID retry before O bound the
// claim to a grant is refused by the harness, never submitted as a fresh
// request (the guard behind duplicate-append).
func TestR02RetryBeforeGrantIsRefused(t *testing.T) {
	t.Parallel()
	w := New(t, 1)
	w.Bus.Fault(hold(to("grant", NodeC)))
	c := w.Submit(NodeC, "early", write("f", 0, "EE"))
	w.Run()
	if _, err := w.Retry("early-retry", c); err == nil || errors.Is(err, origin.ErrIDConflict) {
		t.Fatalf("retry before the grant: %v", err)
	}
	if n := w.A.grantsFor(c.ID); n != 1 {
		t.Fatalf("%d grants", n)
	}
}

// grantOf is the grant A issued for an operation (the origin's own record
// of it is RAM, lost when the origin restarts).
func (s *Sequencer) grantOf(op record.UUID) record.NormalRef {
	for ref, id := range s.grants {
		if id == op {
			return ref
		}
	}
	s.w.fatal("simtest: no grant for %v", op)
	return record.NormalRef{}
}

// TestR02B1RemoteDurableCommitAcceptanceLost is remote b1 with rotation:
// O's COMMIT is durable but never reaches M = A (the choice frame is held,
// so A never accepts or selects it), then A crashes. The RC13 crash path
// adopts O's durable COMMIT from O's own stream: the successor's cut
// commits the slot exactly once. No reply was a success before M's
// acceptance; the early-success negative (a reply before the crash) is
// refuted by the oracle.
func TestR02B1RemoteDurableCommitAcceptanceLost(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		tw := NewTransition(NewRotated(t, seed, rot), "b1", transition.TriggerSequencer)
		if st := tw.Status(tw.Last).State; st != origin.Committed || tw.History.Reply(tw.Last) != nil || tw.A.grantsFor(tw.Last.ID) != 1 {
			t.Fatalf("b1 seeded as state %v reply %+v", st, tw.History.Reply(tw.Last))
		}
		if tw.A.acceptedCommit(tw.A.grantOf(tw.Last.ID)) {
			t.Fatal("M = A accepted the COMMIT it never received")
		}
		noEarlySuccess(t, tw.World, tw.Last)
		tw.Begin()
		s, err := tw.Drive(2)
		served(t, tw, s, err, 0)
		v, _ := tw.SuccessorRead("adopted")
		if got := content(v, tw.File()); got[6:8] != string(tw.Last.Intent.Data) {
			t.Fatalf("durable COMMIT not adopted: %q", got)
		}
		caught(t, tw.World, "early-success", func(tr *sim.ConcurrentTrace) {
			tc := &tr.Calls[tw.Last.index]
			before := tr.Reads[0] // read:before-crash, which lacks the slot
			tc.Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin, Object: tw.File(), Offset: 6, Count: 2}
			tc.Returned = before.Invoked - 1
		})
	})
}

// TestR02RestartAfterPublishedSlot exercises the R19 ledger's published
// path: an origin restarts after its slot was selected, protected,
// published and replied. A's ledger reports all three facts, the slot
// classifies published (O's reply knowledge is RAM), nothing is DECLINEd
// and A installs the successor.
func TestR02RestartAfterPublishedSlot(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewRotated(t, seed, rot)
		o := r02Origin(seed)
		c := w.Submit(o, "done", write("f", 0, "DD"))
		w.Run()
		if state(w, c) != origin.Replied {
			t.Fatalf("not replied: %v", state(w, c))
		}
		grant := w.A.grantOf(c.ID)
		old := w.Launch(o)
		l := w.A.restartLedger(old)
		if len(l.Grants) != 1 || l.Grants[0].Selected != recovery.Yes || l.Grants[0].ResultProtected != recovery.Yes || l.Grants[0].Published != recovery.Yes || l.Grants[0].Choice == nil {
			t.Fatalf("ledger grant %+v", l.Grants)
		}
		w.Crash(o)
		w.Restart(o)
		r := w.RecoverOrigin(o, old)
		if r.Status.Phase != recovery.Serving || r.Verdicts[grant].Class != recovery.ClassPublished {
			t.Fatalf("restart %+v verdict %+v", r.Status, r.Verdicts[grant])
		}
		for _, f := range w.O[o].Frames() {
			if ch, ok := f.(record.OriginChoice); ok && ch.Grant == grant && ch.Choice != 1 {
				t.Fatal("a published slot was DECLINEd")
			}
		}
		if got := content(w.History.Read("final"), w.File()); got != "DDcd" {
			t.Fatalf("final %q", got)
		}
		linearizable(t, w)
	})
}
