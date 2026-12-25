package sequencer_test

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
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

// lookDisks are simulated disks with their own loss of data and of names.
func lookDisks(t *testing.T, seed uint64, data, names vfs.LossMode) func(int) *crashDisk {
	return func(at int) *crashDisk {
		s, err := vfs.NewSimulator(vfs.Config{Seed: seed + uint64(at), DataLoss: data, NamespaceLoss: names})
		if err != nil {
			t.Fatal(err)
		}
		return &crashDisk{Backend: s, sim: s}
	}
}

// Attack 7: does the crash harness lose what a real power cut loses? The journal syncs each
// frame inside Append, and the world crashes a node only between two messages, so in the
// sweep at every message nothing is ever unsynced: the simulator has nothing to lose. What
// a power cut in the middle of an append leaves is in the author's failed-sync test, but
// only as "all of the frame" or "nothing of it" (Keep, Lose); the torn frame, which is the
// usual case, is left out there with a pointer to the journal's own tests.
//
// Here the frame whose sync fails is torn by the crash, or kept or lost by chance, for
// each node of a run. Where the node's disk can be read again, the next authority goes on
// from it, keeps what was decided and what was told, and shows nothing twice: that holds.
// But a torn frame cannot be read again at all by the journals as this world opens them
// (normalnode.SegmentJournals.Open, as a node does at its start): the way of
// docs/design/Torn-tail-repair.md is not in this world, so no test shows a run that goes on
// behind the usual end of a power cut.
//
// RED on purpose (finding X2 of REVIEW-r15-4d3-look.md): it counts those disks.
func TestLook4d3ATornFrameInARun(t *testing.T) {
	for at, name := range map[int]string{inO1: "origin", inA: "A as sequencer and memory", inA + 10: "A as origin"} {
		origin := inO1
		if at >= 10 {
			at, origin = at-10, inA
		}
		for _, loss := range []vfs.LossMode{vfs.Tear, vfs.Random} {
			t.Run(fmt.Sprintf("%s, loss %d", name, loss), func(t *testing.T) {
				t.Parallel()
				hit, unread, resumed := 0, 0, 0
				var why error
				for k := 1; k < 60; k += 3 {
					names := []vfs.LossMode{vfs.Lose, vfs.Keep}[k%2]
					w := beginCrash(t, lookDisks(t, uint64(1000+k), loss, names), origin)
					n := w.nodes[at]
					n.disk.fail = k
					for range 2000 { // the power goes with the sync that fails
						if n.disk.hit || !w.move() {
							break
						}
					}
					if !n.disk.hit {
						break
					}
					hit++
					w.crash(n)
					n.sources = map[record.OriginStream]*segment.OriginSource{} // read what the crash left
					if _, err := n.frames(); err != nil {
						unread, why = unread+1, err
						continue
					}
					decided := w.decisions()
					if err := w.takeover(inA, inB); err != nil {
						t.Fatalf("sync %d: the next authority does not come: %v", k, err)
					}
					w.finish(decided)
					resumed++
				}
				t.Logf("%d power cuts in an append: %d resumed, %d disks unreadable", hit, resumed, unread)
				if hit < 3 {
					t.Fatalf("only %d syncs were hit", hit)
				}
				if unread > 0 {
					t.Errorf("after %d of %d power cuts in an append the node's journal does not open again in this world, last: %v", unread, hit, why)
				}
			})
		}
	}
}
