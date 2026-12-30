package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// statusEtcd says of every attempt what a test tells it to, and counts the reads.
type statusEtcd struct {
	mu         sync.Mutex
	err        error
	controller coord.Launch
	members    []fsapi.UUID
	holder     map[fsapi.UUID]fsapi.UUID // of the reservations
	attempts   int
	reads      int
}

func (e *statusEtcd) GetAttempt(_ context.Context, id fsapi.UUID) (coord.AttemptRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.attempts++
	return coord.AttemptRecord{Attempt: coord.Attempt{Attempt: id, Controller: e.controller, Members: e.members}}, e.err
}

func (e *statusEtcd) GetReservation(_ context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reads++
	attempt, ok := e.holder[v]
	if e.err == nil && !ok {
		return coord.ReservationRecord{}, coord.ErrNotFound
	}
	return coord.ReservationRecord{Reservation: coord.Reservation{Volume: v, Attempt: attempt}}, e.err
}

// alone ends the reads of etcd that n makes by itself, for a test that reads in its place. Else a
// pass of that reader in the middle of the test puts what it saw over what the test read (C63).
func alone(t *testing.T, n *Node) *Node {
	t.Helper()
	if err := n.takeover.reader.Close(); err != nil {
		t.Fatal(err)
	}
	return n
}

// C15. A node that answered a D3 and started again shows the attempt from its disk, who answered,
// and what etcd says of the controller and of the reservation, with etcd away before and after.
func TestStatusOfAnAnsweredAttempt(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	if s := n.AdminTakeover(); s == nil || len(s.Attempts) != 0 || s.Restart != "" {
		t.Fatalf("%+v", s)
	}
	r := h.ask(n, participant.StepGate)
	if _, err := askDoor(t.Context(), h.steps(n), r); err != nil {
		t.Fatal(err)
	}
	line := func(n *Node) (s struct {
		Answered, AnsweredBy, Marks                            string
		LastAsked, Controller, Reservation, Read, Err, Attempt string
	}) {
		t.Helper()
		a := n.AdminTakeover()
		if len(a.Attempts) != 1 || a.AttemptsOmitted != 0 || len(a.Attempts[0].Predecessors) != 1 || a.Attempts[0].Refused != "" {
			t.Fatalf("%+v", a)
		}
		l := a.Attempts[0]
		s.Answered, s.AnsweredBy, s.Marks = strings.Join(l.Answered, ","), strings.Join(l.AnsweredBy, ","), strings.Join(l.Marks, ",")
		s.LastAsked, s.Controller, s.Reservation, s.Read, s.Err, s.Attempt = l.LastAsked, l.Controller, l.Reservation, l.EtcdRead, l.EtcdError, l.Attempt
		return s
	}
	if got := line(n); got.Answered != "D3" || got.LastAsked == "" || got.Attempt != r.Key.Attempt.String() || got.AnsweredBy != r.To.Incarnation.String() || got.Marks != "" {
		t.Fatalf("%+v", got)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}

	// The controller was the launch of this node that answered: it is gone.
	etcd := &statusEtcd{err: errAway, controller: coord.Launch{Node: r.To.Node, Incarnation: r.To.Incarnation}, members: []fsapi.UUID{id(13), id(14)}, holder: map[fsapi.UUID]fsapi.UUID{id(13): r.Key.Attempt}}
	h.cfg.Replication.Takeover.Attempts = etcd
	n = alone(t, h.start())
	h.held(n, HeldGates, FloorWaiting)
	n.readAttempts(t.Context(), etcd)
	if got := line(n); got.LastAsked != "" || got.Controller != "UNKNOWN" || got.Reservation != "UNKNOWN" || got.Read != "" || got.Err == "" || got.AnsweredBy != r.To.Incarnation.String() || got.Marks != "" {
		t.Fatalf("etcd away: %+v", got)
	}
	say := func(err error, change func()) {
		etcd.mu.Lock()
		etcd.err = err
		change()
		etcd.mu.Unlock()
		n.readAttempts(t.Context(), etcd)
	}
	say(nil, func() {})
	owner := r.To.Node.String() + "/" + r.To.Incarnation.String()
	if got := line(n); got.Controller != owner || got.Reservation != "NONE" || got.Read == "" || got.Err != "" || got.Marks != markRestarted {
		t.Fatalf("one of two reservations is gone: %+v", got)
	}
	say(nil, func() { etcd.holder[id(14)] = r.Key.Attempt })
	if got := line(n); got.Reservation != "THIS" {
		t.Fatalf("%+v", got)
	}
	say(errAway, func() { etcd.attempts = 0 })
	if got := line(n); got.Controller != owner || got.Reservation != "THIS" || got.Read == "" || got.Err == "" || got.Marks != markRestarted {
		t.Fatalf("etcd away again: %+v", got)
	}
	say(nil, func() { etcd.holder[id(13)] = id(99) })
	if got := line(n); got.Reservation != "OTHER" || etcd.attempts != 0 {
		t.Fatalf("%+v, and the record was read again %d times", got, etcd.attempts)
	}
	// Nobody asks: from ten minutes on, counted from the start.
	n.takeover.started = time.Now().Add(-nobodyAsks - time.Second)
	if got := line(n); got.Marks != markNobodyAsks+","+markRestarted {
		t.Fatalf("%+v", got)
	}
	// The successor opens the gates, and the line goes.
	h.grants.say(nil)
	next := successorOf(h)
	if err := n.promiseStartup(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if err := n.repl.Install(next); err != nil {
		t.Fatal(err)
	}
	say(nil, func() { etcd.reads = 0 })
	if s := n.AdminTakeover(); len(s.Attempts) != 0 || s.AttemptsOmitted != 0 || etcd.reads != 0 {
		t.Fatalf("after the successor: %+v, %d reads", s, etcd.reads)
	}
}

// An attempt that etcd does not have, and one whose controller goes on.
func TestStatusOfOtherControllers(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := alone(t, h.start())
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	etcd := &statusEtcd{err: coord.ErrNotFound}
	n.readAttempts(t.Context(), etcd)
	if a := n.AdminTakeover().Attempts[0]; a.Controller != "NONE" || a.Reservation != "NONE" || a.EtcdRead == "" || len(a.Marks) != 0 {
		t.Fatalf("%+v", a)
	}
	self := n.Identity()
	for _, c := range []coord.Launch{{Node: self.Node, Incarnation: self.Incarnation}, {Node: id(3), Incarnation: id(31)}} {
		n.takeover.etcd = map[fsapi.UUID]etcdSays{}
		n.readAttempts(t.Context(), &statusEtcd{controller: c})
		if a := n.AdminTakeover().Attempts[0]; !strings.HasPrefix(a.Controller, c.Node.String()) || len(a.Marks) != 0 {
			t.Fatalf("%+v", a)
		}
	}
}

// C30. A node that several things hold tells each of them, with its own error and what ends it.
func TestStatusTellsEveryCause(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start0(t)
	for _, step := range []uint16{participant.StepGate, participant.StepPromise} {
		if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, step)); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	h.grants.say(errAway)
	n = h.start()
	h.held(n, HeldClosed, FloorWaiting)
	s := n.AdminNotInstalled()
	got := map[string]string{s.Reason: s.Error}
	for _, a := range s.Also {
		if got[a.Reason] = a.Error; a.Needs == "" || a.Error == "" {
			t.Errorf("%+v", a)
		}
	}
	if len(s.Also) != 2 || len(got) != 3 || !strings.Contains(got[HeldClosed], "below floor 5") || !strings.Contains(got[HeldGates], "takeover") || !strings.Contains(got[HeldStartupFloor], "WAITING(coordination)") {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(s.Needs, "successor") || !strings.Contains(s.Needs, "no restart helps") {
		t.Fatal(s.Needs)
	}
}

// start0 starts a node that is held by its floor and then completes that.
func (h *heldNode) start0(t *testing.T) *Node {
	t.Helper()
	h.grants.say(errAway)
	n := h.start()
	h.grants.say(nil)
	if err := n.completeFloor(t.Context(), h.auth); err != nil {
		t.Fatal(err)
	}
	return n
}

// The table of part 15 has every reason, and names a restart exactly where the status does.
func TestEveryReasonSaysWhatEndsIt(t *testing.T) {
	doc, err := os.ReadFile("../../docs/spec/Takeover/15-the-status-of-a-takeover.md")
	if err != nil {
		t.Fatal(err)
	}
	all := []string{HeldNoAuthority, HeldFile, HeldClosed, HeldGates, HeldUnanswered, HeldAnswer, HeldAsked, HeldInstalling, HeldRetired, HeldQuarantined, HeldStoreFailed, HeldGeneration, HeldEarlierData, HeldStartupFloor, HeldJoin, HeldEmergency, HeldOther}
	helps := []string{HeldUnanswered, HeldAnswer, HeldQuarantined, HeldStoreFailed, HeldEmergency}
	for _, reason := range all {
		if !strings.Contains(string(doc), "\n| `"+reason+"` | ") {
			t.Errorf("%s is not in the table", reason)
		}
		needs := heldNeeds(reason, FloorWaiting)
		restart := strings.Contains(strings.ReplaceAll(needs, "no restart helps", ""), "restart")
		if needs == "" || restart != slices.Contains(helps, reason) {
			t.Errorf("%s: %q", reason, needs)
		}
	}
	for name, err := range map[string]error{
		HeldStoreFailed: errors.Join(participant.ErrGatesUnanswered, participant.ErrFailed),
		HeldAnswer:      errors.Join(participant.ErrGatesUnanswered, participant.ErrBlocked),
		HeldUnanswered:  fmt.Errorf("%w: %w", ErrStoppedGates, participant.ErrGatesUnanswered),
		HeldGates:       fmt.Errorf("%w: %w", ErrStoppedGates, participant.ErrGatesStopped),
	} {
		if got := heldReason(err); got != name {
			t.Errorf("%v is %s, want %s", err, got, name)
		}
	}
}

// C55. The right of A that a node makes says of a grant with an uncertain end what a refusal can
// name; what that is, TestNoAnswerAfterAnUncertainFrameOfA shows.
func TestTheRightOfANamesAnUncertainGrant(t *testing.T) {
	n := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond}).start()
	self, a := n.Identity(), n.takeover.about
	a.Sequencer = record.Launch{Node: self.Node, Incarnation: self.Incarnation}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	rights, err := n.rightsUnder(a, hash)
	if err != nil {
		t.Fatal(err)
	}
	right, err := servingRights(rights).of(fence.SequencerGate)
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := right.Flusher().(issuedFrontier); !ok || f.Issued != n.issuedUnder(hash) || grantsOf(right) != f.Issued {
		t.Fatalf("%T", right.Flusher())
	}
}

// Many attempts: the last ones that were asked for are shown and the others counted. Etcd is asked
// for no more than those, and once if it is away. An attempt about another authority than that of
// this node is behind those about it, and has no mark.
func TestStatusOfManyAttempts(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := alone(t, h.start())
	for i := range byte(adminAttempts + 2) {
		r := h.ask(n, participant.StepGate)
		r.Key.Attempt = id(120 + i)
		if _, err := askDoor(t.Context(), h.steps(n), r); err != nil {
			t.Fatal(err)
		}
	}
	s := n.AdminTakeover()
	if len(s.Attempts) != adminAttempts || s.AttemptsOmitted != 2 || s.Attempts[0].Attempt != id(125).String() || s.Attempts[3].Attempt != id(122).String() {
		t.Fatalf("%+v", s)
	}
	etcd := &statusEtcd{err: errAway}
	n.readAttempts(t.Context(), etcd)
	if etcd.attempts != 1 {
		t.Fatalf("%d reads of an etcd that is away", etcd.attempts)
	}
	for _, a := range n.AdminTakeover().Attempts {
		if a.EtcdError == "" {
			t.Fatalf("%+v", a)
		}
	}
	etcd.err = nil
	n.readAttempts(t.Context(), etcd)
	if etcd.attempts != 1+adminAttempts {
		t.Fatalf("%d reads", etcd.attempts)
	}
	long := time.Now().Add(-2 * nobodyAsks)
	for _, ours := range []bool{true, false} {
		if !ours {
			n.takeover.trying(successorOf(h))
		}
		shown, _ := n.shownAttempts()
		shown[0].asked.Last = long
		l := shown[0].line(etcdSays{}, coord.Launch{}, long)
		if shown[0].ours != ours || slices.Contains(l.Marks, markNobodyAsks) != ours {
			t.Fatalf("ours %v: %+v", ours, l)
		}
	}
}
