package sequencer_test

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-3 (crashes and restarts in a run, and the joining of the one
// order). My own attacks over the author's joined harness: the real Machine, view,
// verifier and service of A.

// lookRefuseNext lets the gate refuse exactly the next run that asks, and then moves on.
func (j *joined) lookRefuseNext() {
	j.t.Helper()
	asked := len(j.gate.asked)
	j.gate.refuse = fsapi.Busy
	j.until(func() bool { return len(j.gate.asked) > asked })
	j.gate.refuse = nil
}

// Attack 3: missingAffinity and a request that comes before the affinity is protected.
// A session is open and the affinity was left out (its run was refused together with
// another session's). The service publishes it by itself once it is at rest, and from the
// moment it has submitted that run it takes requests. One comes at once and is queued
// behind the affinity's run. The order refuses that run, as it may refuse any run that was
// granted nothing. The request gets its turn all the same. It must not get a claim and a
// terminal answer that only says that the affinity was not there yet.
//
// RED on purpose (finding X1 of REVIEW-r15-4d3-look.md).
func TestLook4d3ARequestBehindARefusedAffinity(t *testing.T) {
	j := newJoined(t)
	other := j.session
	other.Nonce = uid(77)
	first, err := fsapi.NewSessionRequest(other, owner)
	if err != nil {
		t.Fatal(err)
	}
	// Two sessions: the run of the first one brings the affinity, and is refused.
	one, two := j.service.RegisterSession(first), j.service.RegisterSession(j.client)
	j.lookRefuseNext()
	if out := answerOf(j, one); out.State != fsapi.SessionRejected {
		t.Fatalf("the first session: %+v", out)
	}
	if out := answerOf(j, two); out.State != fsapi.SessionReady {
		t.Fatalf("the second session: %+v", out)
	}
	// The service has submitted the missing affinity by now, or does so with this request.
	request := j.move(1, here, there)
	j.lookRefuseNext() // the run of the affinity
	out := answerOf(j, request)
	t.Logf("the request behind the refused affinity: %+v", out)
	if out.State == fsapi.Rejected && out.Claimed {
		t.Errorf("the request was claimed and rejected for good with code %v, only because the affinity's run was refused before it", out.Code)
	}
	// Whatever it was told, the same request again must tell the same, or go through.
	again := answerOf(j, j.move(1, here, there))
	t.Logf("the same again: %+v", again)
	if out.State == fsapi.Rejected && !out.Claimed && again.State != fsapi.Committed {
		t.Errorf("it was as if never asked for, but again it gets %+v", again)
	}
}

// Attack 1: orderwire.repeat with Machine.RunHolds. The author breaks one session once, at
// every eleventh message. Here the session of the open slot breaks, a few messages of the
// repeat get through, it breaks again, and the session to the node that has no part in
// the slot breaks as well. The run ends with one answer and the same slots, no role and
// no carrier refuses anything, and the next run of another origin goes through: nothing of
// the slot that ended is sent again beside it.
func TestLook4d3SessionsBreakTwiceInARun(t *testing.T) {
	for _, origin := range []int{inO1, inA} {
		peer, other := origin, inB
		if origin == inA {
			peer, other = inB, inO1
		}
		const every = 7 // not the author's grid
		for k := 3 + origin; ; k += every {
			w := beginCrash(t, simulated(t, uint64(k), vfs.Lose), origin)
			ended := false
			for range k {
				ended = ended || !w.move()
			}
			w.connect(w.nodes[inA], w.nodes[peer])
			for range k % 4 {
				w.move()
			}
			w.connect(w.nodes[inA], w.nodes[other])
			w.connect(w.nodes[inA], w.nodes[peer])
			w.settle()
			if w.told[2].State != origintxn.Committed || w.seq.Err() != nil || w.errs() != "" {
				t.Fatalf("origin %d, broken after message %d: %+v, engine %v, %s", origin, k, w.told[2], w.seq.Err(), w.errs())
			}
			if got := w.slots(); len(got) != 3+2*12 || slices.Contains(got, record.NormalGrantKind) {
				t.Fatalf("origin %d, message %d: %d slots", origin, k, len(got))
			}
			// The slot has ended, and its messages are still in A's end. A new session, and
			// then a run of another origin.
			w.connect(w.nodes[inA], w.nodes[peer])
			w.rename(w.nodes[inO2], 3)
			w.settle()
			w.connect(w.nodes[inA], w.nodes[peer])
			w.connect(w.nodes[inA], w.nodes[inO2])
			w.settle()
			if w.told[3].State != origintxn.Committed || w.seq.Err() != nil || w.errs() != "" {
				t.Fatalf("origin %d, message %d, the next run: %+v, engine %v, %s", origin, k, w.told[3], w.seq.Err(), w.errs())
			}
			if got := w.slots(); len(got) != 3+3*12 {
				t.Fatalf("origin %d, message %d, the next run: %d slots", origin, k, len(got))
			}
			if ended {
				break
			}
		}
	}
}
