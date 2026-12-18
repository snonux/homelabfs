package simtest

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
)

// Trace 5: O1 receives slot 1 and pauses before any durable choice; O2
// cannot leap the hole however long A steps. O1's exact durable DECLINE
// permits protected NO_EFFECT; its delayed PREPARED_ACCEPT and a redelivered
// original grant cannot later COMMIT. On odd seeds they arrive inside the
// window where O1 is Declined but SELECTED (NO_EFFECT) has not arrived yet;
// on even seeds after the NO_EFFECT reply.
func TestTraceHoleThenDecline(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		window := w.Seed%2 == 1
		w.Bus.Fault(hold(to("PREPARED_ACCEPT", NodeC)))
		if window {
			w.Bus.Fault(hold(to("selected", NodeC)))
		}
		paused := w.Submit(NodeC, "paused", write("f", 0, "PP"))
		w.RunUntil(func() bool { return w.A.granted(paused.ID) })
		next := w.Submit(NodeD, "next", write("f", 2, "NN"))
		w.Run()
		for range 100 { // no deadline exists that could free slot 1
			w.A.pump()
		}
		if last := w.A.Events[len(w.A.Events)-1]; last.Kind != sequencer.Waiting || w.A.granted(next.ID) || state(w, paused) != origin.Staged {
			t.Fatalf("hole leapt: last event %+v, O2 granted %v, O1 %v", last, w.A.granted(next.ID), state(w, paused))
		}
		w.History.Read("hole")
		w.History.Abort(paused)
		if _, err := w.O[NodeC].Origin.Cancel(w.Ctx, paused.ID); err != nil {
			t.Fatal(err)
		}
		w.Run()
		w.deliverLateCommitEvidence(t, paused, window)
		if st := w.Status(paused); st.State != origin.Replied || !st.NoEffect {
			t.Fatalf("paused origin %+v, want NO_EFFECT reply", st)
		}
		if got := content(w.History.Read("final"), w.File()); got != "abNN" {
			t.Fatalf("final %q", got)
		}
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "declined write visible", func(tr *sim.ConcurrentTrace) { setContent(tr, 1, w.File(), "PPNN") })
		caught(t, w, "O2 visible across the hole", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), "abNN"); tr.Calls[0].AbortRequested = false })
	})
}

// deliverLateCommitEvidence hands O1 its delayed PREPARED_ACCEPT and the
// original grant again. In the window O1 must still be Declined afterwards;
// SELECTED is released last. No COMMIT may ever follow the DECLINE.
func (w *World) deliverLateCommitEvidence(t *testing.T, paused *Call, window bool) {
	t.Helper()
	if window && state(w, paused) != origin.Declined {
		t.Fatalf("not in the Declined window: %v", state(w, paused))
	}
	w.Bus.ClearFaults()
	w.Bus.Release(func(m *Message) bool { return m.Label == "PREPARED_ACCEPT" })
	if err := w.O[NodeC].grant(w.grantFrame(paused)); err != nil {
		t.Fatal(err)
	}
	w.Run()
	if window && state(w, paused) != origin.Declined {
		t.Fatalf("late evidence moved a Declined origin to %v", state(w, paused))
	}
	w.Bus.Release(all)
	w.Run()
	for _, f := range w.O[NodeC].Frames() {
		if c, ok := f.(record.OriginChoice); ok && c.Choice == 1 {
			t.Fatal("a COMMIT followed the durable DECLINE")
		}
	}
}

// grantFrame returns the exact grant A sent for a call.
func (w *World) grantFrame(c *Call) []byte {
	for ref, op := range w.A.grants {
		if op == c.ID {
			raw, _ := w.A.Frames.Frame(ref)
			return raw
		}
	}
	w.fatal("no grant for %s", c.Attempt)
	return nil
}

// Trace 6: O2 outside R syncs COMMIT; A selects and publishes in RAM while
// its own disk is blocked. A read and O3's next planning cut include the
// result; O3's staged candidate stays invisible.
func TestTraceOutsideOriginWithBlockedDisk(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.A.Ledger.Blocked = true
		durable := w.A.Ledger.Durable()
		outside := w.Submit(NodeD, "outside", Intent{Kind: "append", Name: "f", Data: []byte("OO")})
		w.Run()
		if got := content(w.History.Read("ram"), w.File()); got != "abcdOO" || state(w, outside) != origin.Replied {
			t.Fatalf("RAM read %q state %v", got, state(w, outside))
		}
		w.Bus.Fault(hold(to("PREPARED_ACCEPT", NodeE)))
		staged := w.Submit(NodeE, "staged", Intent{Kind: "append", Name: "f", Data: []byte("SS")})
		w.Run()
		if g := w.grantFrame(staged); g == nil || state(w, staged) != origin.Staged {
			t.Fatalf("O3 state %v", state(w, staged))
		}
		if got := content(w.History.Read("staged"), w.File()); got != "abcdOO" {
			t.Fatalf("staged candidate visible: %q", got)
		}
		if w.A.Ledger.Durable() != durable {
			t.Fatal("A's blocked disk applied frames")
		}
		// O2's own disk holds the complete history: grant bytes, COMMIT, result.
		if f := w.O[NodeD].Frames(); len(f) != 3 {
			t.Fatalf("outside origin durable frames %d", len(f))
		}
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		if r := w.History.Reply(staged); r == nil || r.Offset != 6 {
			t.Fatalf("O3 not planned on the cut holding O2's result: %+v", r)
		}
		w.History.Read("final")
		clean(t, w)
		linearizable(t, w)
		caught(t, w, "RAM-selected result missing from a read", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), BaselineData) })
		caught(t, w, "staged candidate visible before its request", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), "abcdOOSS") })
	})
}

// Trace 7: a lost PREPARED_ACCEPT or SELECTED never resolves a slot;
// resending the exact original messages completes it with the original
// choice and result. A lost COMMIT_ACCEPT does not block a remote origin: A
// is M and holds the evidence itself (O only records the receipt).
func TestTraceLostReceiptsResend(t *testing.T) {
	t.Parallel()
	for _, label := range []string{"PREPARED_ACCEPT", "COMMIT_ACCEPT", "selected"} {
		t.Run(label, func(t *testing.T) {
			each(t, func(t *testing.T, w *World) {
				w.Bus.Fault(dropFirst(to(label, NodeC)))
				c := w.Submit(NodeC, "lost", write("f", 0, "LL"))
				w.Run()
				if blocks := label != "COMMIT_ACCEPT"; blocks == (state(w, c) == origin.Replied) {
					t.Fatalf("lost %s: state %v", label, state(w, c))
				}
				w.History.Read("stuck")
				w.resend(c)
				w.Run()
				if state(w, c) != origin.Replied {
					t.Fatalf("not replied after resend: %v (%v)", state(w, c), w.Bus.Failed)
				}
				w.History.Read("final")
				linearizable(t, w)
				caught(t, w, "lost receipt rolled back", func(tr *sim.ConcurrentTrace) { setContent(tr, 1, w.File(), BaselineData) })
			})
		})
	}
}

// Without a reconnect, a lost PUBLISHED leaves the client reply unknown. A
// already opened the next grant and the effect is visible, but O defers
// REPLIED and the sequencer re-announces no released slot (Machine.Resend
// has no slot left). The replay after a reconnect, from A's publication log,
// is R02 c3 (TestR02C3PublishedReplayAfterReconnect), which expects REPLIED.
// Safety holds either way: the history is linearizable with the call pending.
func TestTraceLostPublishedCurrentlyLeavesReplyUnknown(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.Bus.Fault(dropFirst(to("published", NodeC)))
		c := w.Submit(NodeC, "lost", write("f", 0, "LL"))
		w.Run()
		w.resend(c)
		next := w.Submit(NodeD, "next", write("f", 2, "NN"))
		w.Run()
		if state(w, c) != origin.Resulted || state(w, next) != origin.Replied {
			t.Fatalf("states %v %v", state(w, c), state(w, next))
		}
		if got := content(w.History.Read("first"), w.File()); got != "LLNN" {
			t.Fatalf("first %q", got)
		}
		w.History.Read("later")
		linearizable(t, w)
		caught(t, w, "observed unreplied effect rolled back", func(tr *sim.ConcurrentTrace) {
			setContent(tr, 1, w.File(), "abNN")
			tr.Reads[1].View.Cut = tr.Reads[1].View.Cut[1:]
		})
	})
}

// resend repeats every exact message of the call's current phase.
func (w *World) resend(c *Call) {
	if st := w.Status(c); st.Grant != nil {
		w.A.ResendAcceptances(c.Node, *st.Grant)
	}
	if err := w.A.Machine.Resend(w.Ctx); err != nil {
		w.fatal("resend: %v", err)
	}
}

// Every message delivered twice: duplicates are idempotent or refused, and
// the history is unchanged.
func TestTraceDuplicatedMessages(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.Bus.Fault(func(m *Message) Action {
			if m.Copy {
				return Deliver
			}
			return Duplicate
		})
		w.Submit(NodeC, "d1", Intent{Kind: "append", Name: "f", Data: []byte("11")})
		w.Submit(NodeD, "d2", Intent{Kind: "append", Name: "f", Data: []byte("22")})
		w.Run()
		if got := content(w.History.Read("final"), w.File()); len(got) != 8 {
			t.Fatalf("final %q", got)
		}
		if len(w.Bus.Rejected) != 0 {
			t.Fatalf("rejected %v", w.Bus.Rejected)
		}
		requireDuplicateRefusals(t, w)
		linearizable(t, w)
		caught(t, w, "duplicate applied twice", func(tr *sim.ConcurrentTrace) {
			setContent(tr, 0, w.File(), content(tr.Reads[0].View, w.File())+"11")
		})
	})
}

// requireDuplicateRefusals requires every handler failure to be the
// expected refusal of a copy: exactly one duplicate REQUEST per origin
// refused EXISTS, and duplicate DURABLEs that arrive after A moved on
// refused STALE. Any other failure means a duplicate broke something.
func requireDuplicateRefusals(t *testing.T, w *World) {
	t.Helper()
	exists := map[string]int{}
	for _, err := range w.Bus.Failed {
		msg := err.Error()
		switch {
		case strings.HasPrefix(msg, "request ") && errors.Is(err, fsapi.Exists):
			exists[msg[:len("request C->A")]]++
		case strings.HasPrefix(msg, "durable ") && errors.Is(err, fsapi.Stale):
		default:
			t.Fatalf("unexpected duplicate failure: %v", err)
		}
	}
	if len(exists) != 2 || exists["request C->A"] != 1 || exists["request D->A"] != 1 {
		t.Fatalf("duplicate REQUEST refusals %v, want one per origin", exists)
	}
}

// An origin restarts between phases (after COMMIT, before SELECTED). Its
// durable COMMIT survives; A's message to the old incarnation is refused by
// the new lifetime; nothing resolves the slot, so O2 still waits.
func TestTraceOriginRestartBetweenPhases(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.Bus.Fault(hold(to("selected", NodeC)))
		c := w.Submit(NodeC, "c", write("f", 0, "CC"))
		w.Run()
		w.Crash(NodeC)
		w.Restart(NodeC)
		var commit bool
		for _, f := range w.O[NodeC].Frames() {
			if ch, ok := f.(record.OriginChoice); ok && ch.Choice == 1 {
				commit = true
			}
		}
		if !commit {
			t.Fatal("durable COMMIT lost across restart")
		}
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		next := w.Submit(NodeD, "next", write("f", 2, "DD"))
		w.Run()
		requireRefusedBy(t, w, "selected", "receiver C")
		if w.A.granted(next.ID) || state(w, c) == origin.Replied {
			t.Fatal("a restart resolved the selected slot")
		}
		if got := content(w.History.Read("final"), w.File()); got != BaselineData {
			t.Fatalf("selected but unpublished slot visible: %q", got)
		}
		linearizable(t, w)
		caught(t, w, "unpublished slot visible", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), "CCcd"); tr.Reads[0].View.Cut = nil })
	})
}
