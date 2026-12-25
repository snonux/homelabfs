package sequencer_test

import (
	"errors"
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
// This was red (finding X1 of REVIEW-r15-4d3-look.md).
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
		t.Run(fmt.Sprintf("origin %d", origin), func(t *testing.T) {
			t.Parallel()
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
		})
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
// This was red (finding X2 of REVIEW-r15-4d3-look.md), since the world had no way to open a
// torn frame. Now it has the daemon's (crashNode.setAside). It does not open each disk,
// and that is a gap of the product: if the length of the last file was durable before its
// bytes, the file ends in zeros, and the daemon and journal-repair-tail refuse the journal
// for good, with every whole frame in it. Then the next authority has to come from the other
// disks, and no decision may be lost.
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
				for k := 1; k < 60; k += shortStride(3) {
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
						unread++
						if !errors.Is(err, errZeros) {
							t.Errorf("sync %d: %v", k, err)
						}
						// The next authority does without this disk, and loses nothing decided.
						n.refused = err
						decided := w.decisions()
						if err := w.takeover(inA, inB); err != nil {
							t.Fatalf("sync %d: the next authority does not come without the refused disk: %v", k, err)
						}
						w.finish(decided)
						continue
					}
					decided := w.decisions()
					if err := w.takeover(inA, inB); err != nil {
						t.Fatalf("sync %d: the next authority does not come: %v", k, err)
					}
					w.finish(decided)
					resumed++
				}
				t.Logf("%d power cuts in an append: %d resumed, %d disks refused for their zeros", hit, resumed, unread)
				if hit < 3 {
					t.Fatalf("only %d syncs were hit", hit)
				}
			})
		}
	}
}

// lookStatus asks the service once, without moving anything.
func (j *joined) lookStatus(number uint64) fsapi.TransactionOutcome {
	j.t.Helper()
	id, err := fsapi.NewIdentityRequest(j.client, number)
	if err != nil {
		j.t.Fatal(err)
	}
	out, err := j.service.GetStatus(id).Wait(j.t.Context())
	if err != nil {
		j.t.Fatal(err)
	}
	return out
}

// Attack 2: settleRefused answers "rejected, as if never asked for" for what the engine
// does not know. That must never be said of a request that has a grant. Here a request of
// A's has its claim protected, a second one is queued behind it, and B says that it is
// lost. The first one is the holder that may never end: it is INDETERMINATE for everybody,
// now and when asked again, and never rejected. The second was granted nothing: for it
// "rejected, not claimed" is true, and INDETERMINATE is allowed.
func TestLook4d3NothingGrantedIsCalledRejected(t *testing.T) {
	j := newJoined(t)
	if out := answerOf(j, j.service.RegisterSession(j.client)); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	first := j.move(1, here, there)
	j.until(func() bool { return j.lookStatus(1).Claimed })
	second := j.move(2, there, here)
	hash, err := record.NormalAuthorityHash(j.authority)
	if err != nil {
		t.Fatal(err)
	}
	j.lock.Lock()
	err = j.machine.PartnerSays(origintxn.OrderKnown{Authority: hash, Launch: launchB, Order: uid(99), Lost: true})
	stuck := j.machine.Stuck()
	j.lock.Unlock()
	if err != nil || stuck == nil {
		t.Fatalf("B's loss: %v; the holder is stuck: %v", err, stuck)
	}
	j.service.Advance()
	j.service.Recheck()
	for range 20 {
		j.lock.Lock()
		_, err := j.machine.Step(t.Context())
		j.lock.Unlock()
		if err != nil {
			t.Fatalf("a step behind the loss: %v", err)
		}
		j.service.Advance()
	}
	check := func(when string, number uint64, out fsapi.TransactionOutcome) {
		t.Helper()
		t.Logf("%s, request %d: state %v, claimed %v, code %v, uncertainty %v", when, number, out.State, out.Claimed, out.Code, out.Uncertainty)
		if number == 1 && out.State != fsapi.Indeterminate {
			t.Errorf("%s: the request with a grant got %+v", when, out)
		}
		if number == 2 && out.State != fsapi.Indeterminate && (out.State != fsapi.Rejected || out.Claimed) {
			t.Errorf("%s: the request behind it got %+v", when, out)
		}
	}
	for number, c := range map[uint64]*fsapi.Completion[fsapi.TransactionOutcome]{1: first, 2: second} {
		select {
		case <-c.Done():
			out, _ := c.Wait(t.Context())
			check("the waiter", number, out)
		default:
			t.Errorf("request %d has no answer", number)
		}
		check("status", number, j.lookStatus(number))
	}
	for number, c := range map[uint64]*fsapi.Completion[fsapi.TransactionOutcome]{1: j.move(1, here, there), 2: j.move(2, there, here)} {
		select {
		case <-c.Done():
			out, _ := c.Wait(t.Context())
			check("again", number, out)
		default:
			t.Errorf("request %d again has no answer", number)
		}
	}
	// With the real Machine the turn of a stuck holder is TurnFailed, so the engine and the
	// service fail for good, and nothing is "answered as proved later" (4d-2) for a run:
	// that way is only open for an ordinary slot at a lost B. Noted, not a finding.
	t.Logf("the service: %v", j.service.Err())
}

// Attack 4: the view has one pending thing, and a reservation beside an ordinary candidate
// or a selected, unpublished write is BUSY, which the planner turns into a terminal
// rejection. "Each needs the Machine's turn first, so they never meet." Here a transaction
// is queued directly behind a write that is not yet published, several times in a row, for
// a write of another origin and of A's own: it must wait for its turn and commit.
func TestLook4d3ATransactionRightBehindAWrite(t *testing.T) {
	for _, o := range []record.Launch{launchO1, launchA} {
		j := newJoined(t)
		if out := answerOf(j, j.service.RegisterSession(j.client)); out.State != fsapi.SessionReady {
			t.Fatalf("%+v", out)
		}
		for n := byte(1); n <= 4; n++ {
			from, to := here, there
			if n%2 == 0 {
				from, to = there, here
			}
			j.put(o, n)
			request := j.move(uint64(n), from, to)
			if n > 2 { // and a second write behind the transaction, before anything moved
				j.put(o, n+10)
			}
			if out := answerOf(j, request); out.State != fsapi.Committed {
				t.Fatalf("origin %x, transaction %d behind an unpublished write: %+v", o.Node[15], n, out)
			}
			last := n
			if n > 2 {
				last = n + 10
			}
			j.until(func() bool { return j.published(last) })
		}
	}
}
