//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// proofRounds is the number of times that one attempt takes the place of another. The volumes share them: each of
// the 8 asks of an attempt has the first two times, and the rest race.
const proofVolumes, proofRounds = 3, 18

// when the second attempt reserves, against the look of the first asker at the reservation
const (
	beforeLook = iota // the first one sees it
	afterLook         // its ask is on the way: only the node can see it
	anyTime           // both race
)

// watchedAttempts calls at around the n-th look at a reservation, counted from the last reset.
type watchedAttempts struct {
	*coord.Client
	mu     sync.Mutex
	looks  int
	n      int
	before func()
	after  func()
}

func (w *watchedAttempts) GetReservation(ctx context.Context, v record.UUID) (coord.ReservationRecord, error) {
	w.mu.Lock()
	w.looks++
	before, after := func() {}, func() {}
	if w.looks == w.n {
		before, after = w.before, w.after
	}
	w.mu.Unlock()
	before()
	defer after()
	return w.Client.GetReservation(ctx, v)
}

func (w *watchedAttempts) set(n int, before, after func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.looks, w.n, w.before, w.after = 0, n, before, after
}

// run asks B and C for all steps, and ends at the first word that is no answer.
func (l *lead) run() (n participant.AskNote, err error) {
	for _, step := range liveSteps {
		for _, m := range []int{l.m, 3 - l.m} {
			if n, err = l.asks(step, m); err != nil || n.Action != participant.AskAnswered {
				return n, err
			}
		}
	}
	return n, nil
}

// Two attempts at once, one led by B and one by C. Both reserve at the same moment: etcd takes one. Then the other
// takes its place by name, before each of the asks of the first one and at any time beside them, and both go on. The
// later one gets every answer. The earlier one is SUPERSEDED, or it had all its answers before; then etcd refuses its
// activation. In the first round of each volume the clients write. Nothing hangs.
func TestProofTwoAttemptsAtOnce(t *testing.T) {
	for turn := range proofVolumes {
		t.Run(itoa(turn), func(t *testing.T) {
			t.Parallel()
			p := newProof(t, startEtcdMembers(t, 1), "", nil).serve(proofOptions())
			d := &duel{proof: p}
			for m := range d.leads {
				d.looks[m] = &watchedAttempts{Client: p.ctl}
				d.leads[m] = p.leadAt(m+1, d.looks[m])
			}
			var last *lead
			for i := turn * proofRounds / proofVolumes; i < (turn+1)*proofRounds/proofVolumes; i++ {
				at := (7*i + 1) % proofRounds // so that the first rounds, with the writes, differ
				look, when := 1+at/2, at%2
				if look > 8 {
					look, when = 1+i%8, anyTime
				}
				last = d.round(look, when, byte(60+2*i))
			}
			last.again(3 - last.m)
			last.judge()
			last.heldAgain()
		})
	}
}

type duel struct {
	*proof
	leads  [2]*lead // at B and at C
	looks  [2]*watchedAttempts
	holder []record.UUID // the attempt that has the reservation
}

// round is one attempt that another one supersedes at a look of its asker. It gives the later one.
func (d *duel) round(look, when int, attempt byte) *lead {
	t := d.t
	t.Helper()
	first := d.reserveBoth(attempt)
	one, two := d.leads[first], d.leads[1-first]
	reserved := make(chan error, 1)
	take := sync.OnceFunc(func() { reserved <- two.reserves(attempt+1, one.attempt.Attempt) })
	nothing := func() {}
	switch when {
	case beforeLook:
		d.looks[first].set(look, take, nothing)
	case afterLook:
		d.looks[first].set(look, nothing, take)
	default:
		d.looks[first].set(look, func() { go take() }, nothing)
	}
	d.looks[1-first].set(0, nil, nil)
	var end participant.AskNote
	var err error
	var both sync.WaitGroup
	both.Go(func() { end, err = one.run() })
	if err := <-reserved; err != nil {
		t.Fatal(err)
	}
	if n, err := two.run(); err != nil || n.Action != participant.AskAnswered {
		t.Fatalf("look %d, %d: the later attempt: %+v, %v", look, when, n, err)
	}
	both.Wait()
	d.holder = []record.UUID{two.attempt.Attempt}
	d.loses(one, end, err, look, when)
	return two
}

// reserveBoth has both reserve at the same moment, instead of whoever has it. It gives the one that etcd took.
func (d *duel) reserveBoth(attempt byte) (first int) {
	d.t.Helper()
	var errs [2]error
	var both sync.WaitGroup
	for m, l := range d.leads {
		l.attempt = coord.Attempt{}
		both.Go(func() { errs[m] = l.reserves(attempt+byte(100*m), d.holder...) })
	}
	both.Wait()
	for m, err := range errs {
		if err != nil && !errors.Is(err, coord.ErrRediscover) && !errors.Is(err, coord.ErrConflict) {
			d.t.Fatalf("daemon %d reserves: %v", m+1, err)
		}
	}
	if (errs[0] == nil) == (errs[1] == nil) {
		d.t.Fatalf("both or none have the reservation: %v", errs)
	}
	if errs[0] != nil {
		return 1
	}
	return 0
}

// loses checks the end of the earlier attempt.
func (d *duel) loses(l *lead, end participant.AskNote, err error, look, when int) {
	t := d.t
	t.Helper()
	whole := end.Action == participant.AskAnswered
	if err != nil || !whole && end.Action != participant.AskSuperseded || whole && (look < 8 && when != anyTime || when == beforeLook) {
		t.Fatalf("look %d, %d: the earlier attempt ends with %+v, %v", look, when, end, err)
	}
	if m := []int{l.m, 3 - l.m}[(look-1)%2]; when == afterLook && look <= 2 && l.answer(participant.StepGate, m) != nil {
		t.Errorf("daemon %d stops its rights for an attempt that has lost the volume", m)
	}
	t.Logf("superseded at look %d, %d: %d, %s", look, when, end.Action, end.Problem)
	if n, err := l.asks(participant.StepRights, 1); !whole && !errors.Is(err, errProofLog) {
		t.Errorf("it goes on: %+v, %v", n, err)
	}
	if _, err := l.p.ctl.Activate(t.Context(), coord.ActivateRequest{Attempt: l.attempt.Attempt, Authority: strings.Repeat("a2", 32), Manifest: strings.Repeat("c3", 32),
		Sequencer: coord.Launch{Node: l.me.Node, Incarnation: l.me.Incarnation}, Partner: coord.Launch{Node: nodeOf(t, l.p.configs[3-l.m]), Incarnation: uuidN(94)},
		Activations: []coord.MemberRevision{{Volume: uuidN(7)}}}); !errors.Is(err, coord.ErrRediscover) && !errors.Is(err, coord.ErrConflict) {
		t.Errorf("etcd on the activation of the earlier attempt: %v", err)
	}
	l.closesNothing()
}

// closesNothing sends the asks of the earlier attempt once more, behind the end of the later one. What was not
// answered before closes nothing any more, and what was gets the same bytes.
func (l *lead) closesNothing() {
	l.t.Helper()
	m := 3 - l.m
	s, err := l.open(l.t.Context(), m)
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, step := range liveSteps[2:] {
		had := l.answer(step, m)
		reply, err := askOn(l.t.Context(), s.TakeoverSession, l.me, l.auth.Closure, l.ask(l.request(step, launchOf(l.p.serves[m]))))
		if err != nil {
			l.t.Fatal(err)
		}
		a, ok := reply.(record.StepAnswer)
		if had != nil && (!ok || !bytes.Equal(a.Answer, had)) {
			l.t.Errorf("step %d of the earlier attempt comes again as %+v", step, reply)
		}
		if had != nil || !ok {
			continue
		}
		if got, err := participant.DecodeAnswer(a.Answer); err != nil || got.Results[0].Outcome != participant.Superseded {
			l.t.Errorf("step %d of the earlier attempt closes behind the later one: %+v, %v", step, got, err)
		}
	}
}

// heldAgain starts B and C again, behind judge. Both are held and serve no client. The other node has the answers of
// before, for the launch that led the attempt, and the next launch of the controller leads it no further.
func (l *lead) heldAgain() {
	l.t.Helper()
	p, m := l.p, 3-l.m
	was := [3]record.Launch{1: launchOf(p.serves[1]), 2: launchOf(p.serves[2])}
	for _, n := range []int{1, 2} {
		p.startOne(n, proofOptions())
		awaitHeld(l.t, p.configs[n], "the next launch", func(h *admin.NotInstalled) bool { return h != nil && h.Reason == normalnode.HeldClosed })
		if r, err := p.serves[n].node.Client().Root(); err == nil {
			l.t.Errorf("daemon %d serves the root %v", n, r)
		}
	}
	old := &controller{t: l.t, s: p.serveCluster, me: l.me, peer: newAsker(l.t, p.serveCluster, l.m, l.me.Incarnation), auth: l.auth, hash: l.hash, attempt: l.attempt}
	s, _ := old.session(m)
	for _, step := range liveSteps {
		if got, refusal := old.says(s, old.request(step, was[m])); !bytes.Equal(got, l.answer(step, m)) {
			l.t.Errorf("step %d at the next launch of daemon %d: %x, %s", step, m, got, refusal)
		}
	}
	next := p.leadAt(l.m, nil)
	next.intends(l.attempt)
	if slices.Contains(was[:], next.me) {
		l.t.Fatal("the same launch again")
	}
	if n, err := next.asks(participant.StepRights, m); err != nil || n.Action != participant.AskNeedsOperator || n.Problem != "controller-restarted" {
		l.t.Errorf("the next launch of the controller: %+v, %v", n, err)
	}
}
