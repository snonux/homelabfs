package normalnode

// Review of T6 step 7, the local request (058643ca): a controller asks its own node through
// Node.AskSelf and the same participant.Door as a session.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// hangSelfEtcd is selfEtcd whose next reservation read waits until let is closed or ctx ends.
type hangSelfEtcd struct {
	*selfEtcd
	hang    atomic.Bool
	entered chan struct{}
	let     chan struct{}
}

func (e *hangSelfEtcd) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	if e.hang.Load() {
		select {
		case <-e.entered:
		default:
			close(e.entered)
		}
		select {
		case <-e.let:
		case <-ctx.Done():
			return coord.ReservationRecord{}, ctx.Err()
		}
	}
	return e.selfEtcd.GetReservation(ctx, v)
}

func ofSelfHang(t *testing.T) (*heldNode, *Node, *hangSelfEtcd) {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	inner := &selfEtcd{h: h, attempt: id(92)}
	e := &hangSelfEtcd{selfEtcd: inner, entered: make(chan struct{}), let: make(chan struct{})}
	h.cfg.Replication.Takeover.Attempts = e
	h.grants.say(errAway)
	n := h.start()
	who := n.Identity()
	inner.set(record.Launch{Node: who.Node, Incarnation: who.Incarnation}, id(92))
	return h, n, e
}

func ofSelfServing(t *testing.T) (*heldNode, *Node, *selfEtcd) {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	e := &selfEtcd{h: h, attempt: id(92)}
	h.cfg.Replication.Takeover.Attempts = e
	h.cfg.Replication.AuthorityFile = filepath.Join(t.TempDir(), "authority")
	h.cfg.Replication.Roles = &RoleConfig{Committed: StoreBaseline{Store: roleStore(t, h.auth), Exclusive: new(sync.Mutex), Limits: storeLimits, MaxBytes: 1 << 20},
		Trust: allowChecks{}, Journals: NewSharedJournals(newSyncDisk(t), sharedLimits), Carrier: carrier{}, Journal: id(60), PermissionView: id(77), Budget: viewBudget(t), Limits: simLimits}
	h.grants.say(errAway)
	n := h.start()
	h.take(n, roleC)
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrPromiseStartup) {
		t.Fatal(ok, err)
	}
	h.steps(n)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	who := n.Identity()
	e.set(record.Launch{Node: who.Node, Incarnation: who.Incarnation}, id(92))
	return h, n, e
}

func thisLaunch(n *Node) record.Launch {
	id := n.Identity()
	return record.Launch{Node: id.Node, Incarnation: id.Incarnation}
}

// AskSelf stores the same bytes the door gives this launch, and D3 stops a later install.
func TestReviewT6SelfAskSelfIsTheSameDoor(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	ask.Cluster = n.Identity().Cluster
	e.set(e.controller(), ask.Key.Attempt)
	got, err := n.AskSelf(t.Context(), ask)
	if err != nil || got.By != thisLaunch(n) {
		t.Fatalf("%+v, %v", got, err)
	}
	a, err := participant.DecodeAnswer(got.Answer)
	if err != nil || a.Launch != thisLaunch(n) || a.Cluster != n.Identity().Cluster {
		t.Fatalf("answer %+v, %v", a, err)
	}
	again, err := n.takeover.door.Ask(t.Context(), thisLaunch(n), ask)
	if err != nil || !bytes.Equal(again.Answer, got.Answer) {
		t.Fatalf("the door after AskSelf: %v", err)
	}
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatalf("install after D3: %v, %v", ok, err)
	}
}

// The asker is this launch. A request meant for another launch of this node is OTHER_LAUNCH, not a nameless refusal.
func TestReviewT6SelfAskerIsThisLaunchNotTheRequest(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	ask.To.Incarnation = id(99)
	_, err := n.AskSelf(t.Context(), ask)
	if !errors.Is(err, participant.ErrOtherLaunch) || h.answers() != 0 {
		t.Fatalf("To of another launch: %v, %d answers", err, h.answers())
	}
}

// Another incarnation of this node as the controller is refused, and nothing is stored.
func TestReviewT6SelfAnotherIncarnationIsNotTheController(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	who := thisLaunch(n)
	e.set(record.Launch{Node: who.Node, Incarnation: id(99)}, ask.Key.Attempt)
	if _, err := n.AskSelf(t.Context(), ask); err == nil || h.answers() != 0 {
		t.Fatalf("answered another incarnation: %v, %d answers", err, h.answers())
	}
}

// A node that serves stops its rights when its own launch asks D3 through AskSelf.
func TestReviewT6SelfServingNodeStopsItsRights(t *testing.T) {
	h, n, e := ofSelfServing(t)
	rights, err := n.rightsUnder(h.auth, h.hash())
	if err != nil || len(rights) == 0 {
		t.Fatal(rights, err)
	}
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	got, err := n.AskSelf(t.Context(), ask)
	if err != nil || len(got.Answer) == 0 {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, r := range rights {
		if _, err := r.Admit(); err == nil {
			t.Fatalf("%s is given behind AskSelf D3", r.Domain().Kind)
		}
	}
}

// An emergency refuses a stored answer of AskSelf, as it refuses one of a session.
func TestReviewT6SelfEmergencyRefusesAStoredAnswer(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	if _, err := n.AskSelf(t.Context(), ask); err != nil {
		t.Fatal(err)
	}
	n.emergencyBarred = func() error { return ErrEmergencyActive }
	if r, err := n.AskSelf(t.Context(), ask); !errors.Is(err, participant.ErrEmergency) || r.Answer != nil || h.answers() != 1 {
		t.Fatalf("stored answer in an emergency: %+v, %v, %d answers", r, err, h.answers())
	}
}

// A hung reservation ends with the caller's deadline, and nothing is stored.
func TestReviewT6SelfDeadlineEndsAHungLook(t *testing.T) {
	h, n, e := ofSelfHang(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	e.hang.Store(true)
	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := n.AskSelf(ctx, ask); done <- err }()
	select {
	case <-e.entered:
	case err := <-done:
		t.Fatalf("the look ended before it hung: %v", err)
	}
	if err := <-done; err == nil || h.answers() != 0 {
		t.Fatalf("hung look: %v, %d answers", err, h.answers())
	}
	e.hang.Store(false)
	close(e.let)
	if _, err := n.AskSelf(t.Context(), ask); err != nil || h.answers() != 1 {
		t.Fatalf("after the hang: %v, %d answers", err, h.answers())
	}
}

// Cancelling AskSelf while the answer disk hangs ends the wait. What was stopped stays stopped.
func TestReviewT6SelfCancelDuringAStepKeepsWhatStopped(t *testing.T) {
	h, n, e := ofSelf(t)
	root := h.answersOn(n)
	n.services = append(n.services, n.takeover.answers)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	root.mu.Lock()
	root.hang = true
	root.mu.Unlock()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := n.AskSelf(ctx, ask); done <- err }()
	select {
	case <-root.hangs:
	case err := <-done:
		t.Fatalf("the step ended before the disk hung: %v", err)
	}
	stop()
	if err := <-done; err == nil {
		t.Fatal("cancelled ask returned an answer")
	}
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, participant.ErrGatesStopped) && !errors.Is(err, participant.ErrAsked) {
		t.Fatalf("after cancel: install %v, %v", ok, err)
	}
	close(root.let)
}

// AskSelf and the door share one place: a session-style ask is BUSY while AskSelf holds it.
func TestReviewT6SelfAskSelfAndDoorShareThePlace(t *testing.T) {
	h, n, e := ofSelfHang(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	e.hang.Store(true)
	done := make(chan error, 1)
	go func() { _, err := n.AskSelf(context.Background(), ask); done <- err }()
	select {
	case <-e.entered:
	case err := <-done:
		t.Fatalf("AskSelf ended before it hung: %v", err)
	}
	if _, err := n.takeover.door.Ask(t.Context(), thisLaunch(n), ask); !errors.Is(err, participant.ErrBusy) {
		t.Fatalf("door beside AskSelf: %v", err)
	}
	e.hang.Store(false)
	close(e.let)
	if err := <-done; err != nil || h.answers() != 1 {
		t.Fatalf("AskSelf: %v, %d answers", err, h.answers())
	}
}

// EndSteps ends a hung AskSelf, and no later AskSelf begins.
func TestReviewT6SelfShutdownEndsAHungAsk(t *testing.T) {
	h, n, e := ofSelfHang(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	e.hang.Store(true)
	done := make(chan error, 1)
	go func() { _, err := n.AskSelf(context.Background(), ask); done <- err }()
	select {
	case <-e.entered:
	case err := <-done:
		t.Fatalf("AskSelf ended before it hung: %v", err)
	}
	if err := n.EndSteps(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || h.answers() != 0 {
		t.Fatalf("hung ask at the end: %v, %d answers", err, h.answers())
	}
	if _, err := n.AskSelf(t.Context(), ask); err == nil || h.answers() != 0 {
		t.Fatalf("asked after EndSteps: %v, %d answers", err, h.answers())
	}
}

// An empty cluster is refused, and a request of this cluster from Identity is answered.
func TestReviewT6SelfClusterMustBeThisCluster(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	ask.Cluster = record.UUID{}
	if _, err := n.AskSelf(t.Context(), ask); !errors.Is(err, participant.ErrInvalid) || h.answers() != 0 {
		t.Fatalf("empty cluster: %v, %d answers", err, h.answers())
	}
	ask.Cluster = n.Identity().Cluster
	if _, err := n.AskSelf(t.Context(), ask); err != nil || h.answers() != 1 {
		t.Fatalf("this cluster: %v, %d answers", err, h.answers())
	}
}

// After a restart the new launch is not the old controller, and the stored answer is not given to it.
func TestReviewT6SelfRestartedLaunchIsNotTheOldController(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	old := thisLaunch(n)
	e.set(old, ask.Key.Attempt)
	if _, err := n.AskSelf(t.Context(), ask); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	n = h.start()
	ask.To = thisLaunch(n)
	if thisLaunch(n) == old {
		t.Fatal("the restart kept the launch")
	}
	if _, err := n.AskSelf(t.Context(), ask); err == nil {
		t.Fatal("the new launch got the old answer")
	}
	if h.answers() != 1 {
		t.Fatalf("%d answers after the refused restart ask", h.answers())
	}
}

// Without the key a well-formed request is refused, and nothing is written.
func TestReviewT6SelfWithoutTheKeyAValidRequestWritesNothing(t *testing.T) {
	h := newHeldNode(t, nil)
	h.grants.say(errAway)
	n := h.start()
	if _, err := n.AskSelf(t.Context(), h.ask(n, participant.StepGate)); !errors.Is(err, ErrNoTakeover) {
		t.Fatalf("asked without the key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.cfg.ControlDir, participant.Directory)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("answer store without the key: %v", err)
	}
}

// Two AskSelf of one request, 200 lives: one stored answer, and the race detector sees both.
func TestReviewT6SelfTwoAsksAtOnceKeepOneAnswer(t *testing.T) {
	for i := range 200 {
		h, n, e := ofSelf(t)
		ask := h.ask(n, participant.StepGate)
		e.set(e.controller(), ask.Key.Attempt)
		var a, b participant.Response
		var ea, eb error
		var wg sync.WaitGroup
		wg.Go(func() { a, ea = n.AskSelf(context.Background(), ask) })
		wg.Go(func() { b, eb = n.AskSelf(context.Background(), ask) })
		wg.Wait()
		if h.answers() != 1 {
			t.Fatalf("life %d: %d answers, %v %v", i, h.answers(), ea, eb)
		}
		if ea != nil && !errors.Is(ea, participant.ErrBusy) && !errors.Is(ea, participant.ErrNotYet) {
			t.Fatalf("life %d first: %v", i, ea)
		}
		if eb != nil && !errors.Is(eb, participant.ErrBusy) && !errors.Is(eb, participant.ErrNotYet) {
			t.Fatalf("life %d second: %v", i, eb)
		}
		if ea == nil && eb == nil && !bytes.Equal(a.Answer, b.Answer) {
			t.Fatalf("life %d: two answers", i)
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A wrong closure of a predecessor this node knows is refused, and nothing is stored.
func TestReviewT6SelfWrongClosureStoresNothing(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	ask.Closure = id(77)
	if _, err := n.AskSelf(t.Context(), ask); !errors.Is(err, participant.ErrInvalid) || h.answers() != 0 {
		t.Fatalf("wrong closure: %v, %d answers", err, h.answers())
	}
}

// Etcd away: AskSelf is not yet shown, and nothing is stored.
func TestReviewT6SelfEtcdAwayStoresNothing(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	e := &awaySelfEtcd{selfEtcd: &selfEtcd{h: h, attempt: id(92)}}
	h.cfg.Replication.Takeover.Attempts = e
	h.grants.say(errAway)
	n := h.start()
	who := n.Identity()
	e.set(record.Launch{Node: who.Node, Incarnation: who.Incarnation}, id(92))
	if _, err := n.AskSelf(t.Context(), h.ask(n, participant.StepGate)); !errors.Is(err, participant.ErrNotYet) || h.answers() != 0 {
		t.Fatalf("etcd away: %v, %d answers", err, h.answers())
	}
}

type awaySelfEtcd struct{ *selfEtcd }

func (e *awaySelfEtcd) GetAttempt(context.Context, fsapi.UUID) (coord.AttemptRecord, error) {
	return coord.AttemptRecord{}, errAway
}

// After Close, AskSelf returns an error and does not panic.
func TestReviewT6SelfAfterCloseReturnsAnError(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := n.AskSelf(t.Context(), ask); err == nil {
		t.Fatal("asked after Close")
	}
}
