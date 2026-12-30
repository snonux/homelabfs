package takeover

// Attacks of the independent review of T19 (task ad5; docs/reviews/REVIEW-ad5-t18.md, "Part T19"). Each test of a
// finding holds what the code does today; the cure turns it round.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Finding 1. A node that kept a promise says what a real one does (TestReviewAd5T19ANodeSaysItsOwnPromiseIsNoBlock in
// normalnode): its closed floor is no block for the attempt that closed it, nor for the next one. So the look right before C3
// passes, and a later command comes as far. A floor that somebody closed whom the node never answered still ends both.
func TestReviewAd5T19ThePromiseDoesNotBlockItsOwnAttempt(t *testing.T) {
	w, b := fenced(t)
	s := w.atC()
	a := s.start(w.command())
	if got := s.run(a); got != atC4 || b.asked != 1 {
		t.Fatalf("%s, C3 was asked %d times", got, b.asked)
	}
	for n, x := range w.nodes {
		if x.shut != a.ID() || x.facts.Epoch < 2 {
			t.Fatalf("node %s kept no promise: %+v", n, x.facts)
		}
	}
	cmd := w.command()
	cmd.Supersedes = []record.UUID{a.ID()}
	next := s.start(cmd)
	if got := s.run(next); got != atC4 || b.asked != 2 {
		t.Fatalf("the next attempt: %s, C3 was asked %d times", got, b.asked)
	}
	w.nodes[id(nodeB)].shut = id(201)
	cmd.Supersedes = []record.UUID{next.ID()}
	if _, err := s.Start(t.Context(), cmd); !slices.Contains(names(err), BlockStopped) {
		t.Fatalf("a promise of nobody: %v", err)
	}
}

// The same right before C3: the floor of B is closed by somebody else behind C2, and no guest is stopped.
func TestAnotherPromiseBehindC2EndsTheAttemptBeforeC3(t *testing.T) {
	w, b := fenced(t)
	s := w.atC()
	w.nodes[id(nodeC)].onAsk = func(r participant.Request) {
		if r.Key.Code == participant.StepRights { // C is the last one that is asked
			w.mu.Lock()
			defer w.mu.Unlock()
			w.nodes[id(nodeB)].shut = id(201)
		}
	}
	if got := s.run(s.start(w.command())); got != "NEEDS_OPERATOR("+BlockStopped+")" || b.asked != 0 {
		t.Fatalf("%s, C3 was asked %d times", got, b.asked)
	}
}

// Finding 2. X ran at B with the launch 34 of C. C is started again, and a person moves the damaged directory of X out of
// the log of the asks, as rule 9 of 9a says. The attempt log still names the pair of X, so C4 misses launch 34 by name.
func TestReviewAd5T19AMovedAskLogLosesNoLaunch(t *testing.T) {
	w, b := fenced(t)
	s := w.atB()
	x := s.start(w.command())
	if got := s.run(x); got != atC4 {
		t.Fatal(got)
	}
	w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
	_ = s.asks.Close()
	dir := participant.AskDirectory + "/" + id(theCluster).String()
	if err := errors.Join(s.disk.Rename(t.Context(), dir+"/"+x.ID().String(), "kept-for-a-person"), s.disk.SyncDir(t.Context(), dir), s.disk.SyncDir(t.Context(), ".")); err != nil {
		t.Fatal(err)
	}
	s = w.sit(s.self, s.disk) // the same launch opens the log again
	cmd := w.command()
	cmd.Supersedes = []record.UUID{x.ID()}
	s.missed(b, s.start(cmd), launch(nodeC, lifeC))
}

// C starts again between the command and D1. The attempt log has the pair of the command, so the attempt ends, and nobody
// was asked for it.
func TestAPairOtherThanInTheAttemptLogEndsIt(t *testing.T) {
	w := newWorld(t)
	s := w.atB()
	a := s.start(w.command())
	w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
	if got := s.run(a); got != "SUPERSEDED(changed:pair)" || len(w.asked) != 0 {
		t.Fatal(got, len(w.asked))
	}
	if by, _ := w.reservedByNow(); by.Valid() {
		t.Fatalf("%v has the volume in etcd", by)
	}
}

// missed is an attempt that knows of a launch which C3 does not name, then of one that nothing closes, and then of its end.
func (s *seat) missed(b *broker, a *Attempt, l record.Launch) {
	t := s.w.t
	t.Helper()
	if got := s.waits(a); got != BlockDiscovery || !strings.Contains(a.detail, l.Incarnation.String()) {
		t.Fatalf("C3 does not know the launch: %s, %s", got, a.detail)
	}
	b.knows = append(b.knows, l)
	if got := s.waits(a); got != "WAITING(open-after-C3:"+l.Node.String()+")" {
		t.Fatalf("nothing closes the launch: %s", got)
	}
	b.proofs = append(b.proofs, proof(l, 200))
	if got := s.run(a); got != atC4 {
		t.Fatal(got)
	}
	if c := s.closedBy(t, a)[fence.Key{Kind: fence.OriginChoice, Launch: l, Predecessor: s.w.hash}]; c.Ref != (record.Hash{200}) {
		t.Fatalf("the launch is closed by %+v", c)
	}
}

// Finding 2, the other way: C began X before D2, was started again, and began Y, which etcd has; then it was started once
// more. The controller at B finds only Y in etcd. The log at C has the launch of X, and the facts of C say it.
func TestReviewAd5T19ALaunchOnlyTheOtherNodeKnows(t *testing.T) {
	w, b := fenced(t)
	c := w.atC()
	x := c.start(w.command()) // it never came to D2
	_ = c.asks.Close()
	w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
	c = w.sit(launch(nodeC, 90), c.disk)
	cmd := w.command()
	cmd.Supersedes = []record.UUID{x.ID()}
	y := c.start(cmd)
	c.client.before = func(call string) {
		if by, _ := w.reservedByNow(); by == y.ID() {
			c.disk.Left = 0
		}
	}
	if _, err := y.Run(t.Context()); err == nil {
		t.Fatal("no end")
	}
	c.disk.Left = -1
	known, err := c.cfg.Attempts.Launches(t.Context(), id(volume), w.hash)
	if err != nil {
		t.Fatal(err)
	}
	w.nodes[id(nodeC)].facts.By, w.nodes[id(nodeC)].facts.Launches = launch(nodeC, 91), known
	s := w.atB()
	cmd.Supersedes, cmd.NodesGone = []record.UUID{y.ID()}, []record.UUID{id(nodeC)}
	b.knows, b.proofs = []record.Launch{launch(nodeC, 90)}, append(b.proofs, proof(launch(nodeC, 90), 2))
	s.missed(b, s.start(cmd), launch(nodeC, lifeC))
}

// Finding 3. A was started again under the authority: that launch has the choice right of its node. If a node knows it, C4
// misses it until C3 names it and proves its end, also if only the first look heard of it. If no node knows it, only C3 can:
// named, it is missed, also if C3 does not name it any more; and if it never did, nothing here can tell (rule 4 of T19b).
func TestReviewAd5T19ALaterLaunchOfA(t *testing.T) {
	later := launch(nodeA, 77)
	for _, told := range []bool{false, true} {
		w, b := fenced(t)
		s := w.atC()
		if told {
			w.nodes[id(nodeB)].facts.Launches = []record.Launch{later}
			a := s.start(w.command())
			w.nodes[id(nodeB)].facts.Launches = nil // the session is over
			s.missed(b, a, later)
			continue
		}
		k := participant.Rights(w.authority, w.hash, later)
		if len(k) != 1 || k[0].Kind != fence.OriginChoice {
			t.Fatalf("%v", k)
		}
		a := s.start(w.command())
		b.domains = []fence.Domain{{Key: k[0]}}
		if got := s.waits(a); got != waitsFor(nodeA) {
			t.Errorf("named: %s", got)
		}
		b.domains = nil
		if got := s.waits(a); got != BlockDiscovery { // C4 keeps what was named once (K2 of the review of T10)
			t.Errorf("not named any more: %s", got)
		}
		w, _ = fenced(t)
		s = w.atC()
		if got := s.run(s.start(w.command())); got != atC4 {
			t.Errorf("never named: %s", got)
		}
	}
}

// Finding 4. A reply that C3 brings closes a view and nothing else: one for the gate and the choice of A, with the
// promise of the attempt, is dropped, and C4 waits for the attestation. A refusal still counts, whatever it is about.
func TestReviewAd5T19AReplyOfC3ClosesNoRightOfA(t *testing.T) {
	w, b := fenced(t)
	b.proofs = nil
	s := w.atC()
	a := s.start(w.command())
	b.onAsk = func() {
		for _, k := range participant.Rights(w.authority, w.hash, launch(nodeA, lifeA)) {
			b.replies = append(b.replies, fence.Reply{Domain: k, Answer: fence.AnswerClosed, Promise: w.sent(a.ID())[0]})
		}
	}
	if got := s.waits(a); got != waitsFor(nodeA) || len(b.replies) == 0 {
		t.Fatalf("%s with %d replies", got, len(b.replies))
	}
	for k := range s.closedBy(t, a) {
		if k.Launch == launch(nodeA, lifeA) {
			t.Fatalf("%s is closed", k)
		}
	}
	b.replies[0].Answer = fence.AnswerConflict
	if got := s.run(a); got != "QUARANTINED(conflict-at-C3)" {
		t.Fatal(got)
	}
}

// Finding 5. A damaged log of an old attempt is seen by the look: a command is refused by its directory before anybody is asked, and
// one that is damaged after D5 ends the attempt before C3, with A not stopped. Once the directory is moved a command goes on.
func TestReviewAd5T19AnOldDamagedLogIsFoundBeforeTheStop(t *testing.T) {
	for _, late := range []bool{false, true} {
		w, b := fenced(t)
		s := w.atC()
		first := s.start(w.command())
		if got := s.run(first); got != atC4 {
			t.Fatal(got)
		}
		cmd := w.command()
		cmd.Supersedes = []record.UUID{first.ID()}
		second := s.start(cmd)                                  // from here the log of the volume names another attempt
		cmd.Supersedes = []record.UUID{second.ID(), first.ID()} // etcd has the first one
		dir := "transition-v1/" + id(theCluster).String() + "/attempts/" + first.ID().String()
		bend := func() { damage(t, s, dir+fmt.Sprintf("/r%020d.hfsntrx", 3)) }
		asks, before := len(w.asked), b.asked
		if late {
			a := s.start(cmd)
			w.nodes[id(nodeC)].onAsk = func(r participant.Request) {
				if r.Key.Code == participant.StepRights { // C is the last one that is asked
					bend()
				}
			}
			if got := s.run(a); got != BlockAttemptLog || b.asked != before {
				t.Fatalf("%s, C3 was asked %d times", got, b.asked-before)
			}
			cmd.Supersedes = []record.UUID{a.ID()}
			asks = len(w.asked)
			w.nodes[id(nodeC)].onAsk = nil
		} else {
			bend()
		}
		_, err := s.Start(t.Context(), cmd)
		refused := new(Refused)
		if !slices.Equal(names(err), []string{BlockAttemptLog}) || !errors.As(err, &refused) || !strings.Contains(refused.Lines[0].Needs, dir+",") || len(w.asked) != asks || b.asked != before {
			t.Fatalf("late %v: %v, %d asks", late, err, len(w.asked)-asks)
		}
		if err := errors.Join(s.disk.Rename(t.Context(), dir, "kept-for-a-person"), s.disk.SyncDir(t.Context(), ".")); err != nil {
			t.Fatal(err)
		}
		if got := s.run(s.start(cmd)); got != atC4 {
			t.Fatalf("late %v, moved: %s", late, got)
		}
	}
}

// Finding 6. One view of B answers with another promise, and an exclusion covers all of B. The answer is none, so the
// exclusion closes the launch as a whole.
func TestReviewAd5T19AWrongAnswerHidesNoExclusion(t *testing.T) {
	w, b := fenced(t)
	b.domains = []fence.Domain{{Key: fence.Key{Kind: fence.View, Launch: launch(nodeB, lifeB), View: id(50), Predecessor: w.hash}}}
	b.replies = []fence.Reply{{Domain: b.domains[0].Key, Answer: fence.AnswerClosed, Promise: []byte("of another attempt")}}
	s := w.atC()
	a := s.start(w.command())
	if got := s.waits(a); got != waitsFor(nodeB) {
		t.Fatal("without the exclusion:", got)
	}
	b.proofs = append(b.proofs, proof(launch(nodeB, lifeB), 2, id(50)))
	if got := s.run(a); got != atC4 {
		t.Fatal(got)
	}
	n := 0
	for k, c := range s.closedBy(t, a) {
		if k.Launch == launch(nodeB, lifeB) {
			if n++; c.Method != fence.Fenced {
				t.Errorf("%s: %+v", k, c)
			}
		}
	}
	if n != 3 {
		t.Fatalf("%d of 3 domains of B are closed", n)
	}
}

// No finding. Two attempts race through C1: at each ask of the older one, the younger one comes in between at another node
// and takes the volume. The older one never comes to C3, no node answers the older one behind the younger one's
// promise, and nothing is quarantined.
func TestReviewAd5T19TwoAttemptsRace(t *testing.T) {
	for at := 1; at <= 8; at++ {
		w, b := fenced(t)
		old := w.atC()
		n := 0
		race := func(participant.Request) {
			if n++; n != at {
				return
			}
			w.reserve(id(210), launch(nodeB, lifeB), []record.UUID{w.reservedByOnly()})
			w.mu.Lock() // the younger promise is at every node
			defer w.mu.Unlock()
			for _, x := range w.nodes {
				x.facts.Epoch, x.facts.Term = 3, 3
			}
		}
		for _, x := range w.nodes {
			x.onAsk = race
		}
		a := old.start(w.command())
		st, err := a.Run(t.Context())
		if err != nil || !st.Superseded || b.asked != 0 || strings.Contains(st.Name(), "QUARANTINED") {
			t.Errorf("ask %d: %v %v, C3 asked %d times", at, st, err, b.asked)
		}
	}
}

func (w *world) reservedByOnly() record.UUID { by, _ := w.reservedByNow(); return by }

// No finding. The proof is gone, or refused, between two tries of C4 and after a write that failed: what was closed by a
// record alone never stands without its proof.
func TestReviewAd5T19ARecordAloneIsNoClose(t *testing.T) {
	w, b := fenced(t)
	s := w.sit(launch(nodeC, lifeC), newDisk(t, 4, vfs.Lose, vfs.Lose))
	a := s.start(w.command())
	b.domains = []fence.Domain{{Key: fence.Key{Kind: fence.View, Launch: launch(nodeB, lifeB), View: id(50), Predecessor: w.hash}}}
	if got := s.waits(a); got != waitsFor(nodeB) { // A has its records
		t.Fatal(got)
	}
	b.domains, b.refused = nil, map[record.Hash]bool{{1}: true}
	if got := s.waits(a); got != waitsFor(nodeA) {
		t.Fatal(got)
	}
	ctx, leave := context.WithCancel(t.Context())
	leave()
	if _, err := a.Run(ctx); err == nil {
		t.Fatal("no end")
	}
	b.refused = nil
	if got := s.run(a); got != atC4 {
		t.Fatal(got)
	}
}
