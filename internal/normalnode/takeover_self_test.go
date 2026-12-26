package normalnode

// A controller asks its own node without a session (T6 step 7, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "The one door"). The ask goes through the same
// participant.Door as a session, with this launch as the asker. Nothing here starts a controller.

import (
	"context"
	"encoding/hex"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// selfEtcd names this node's launch as the controller of every attempt, and reserves its volumes for it.
type selfEtcd struct {
	h *heldNode

	mu      sync.Mutex
	launch  record.Launch
	attempt record.UUID
}

func (e *selfEtcd) set(launch record.Launch, attempt record.UUID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.launch, e.attempt = launch, attempt
}

func (e *selfEtcd) GetAttempt(_ context.Context, attempt fsapi.UUID) (coord.AttemptRecord, error) {
	e.mu.Lock()
	launch := e.launch
	e.mu.Unlock()
	hash, err := record.NormalAuthorityHash(e.h.auth)
	counters := cluster.History{Epoch: countersOf(attempt), CoordinatorTerm: countersOf(attempt)}
	a := coord.Attempt{Attempt: attempt, Controller: coord.Launch{Node: launch.Node, Incarnation: launch.Incarnation},
		Trigger: coord.TriggerSequencer, Predecessors: []string{hex.EncodeToString(hash[:])}}
	for _, v := range e.h.auth.Volumes {
		a.Members = append(a.Members, v.Volume)
		a.Reserved = append(a.Reserved, coord.MemberReservation{Volume: v.Volume, History: counters})
	}
	return coord.AttemptRecord{Attempt: a}, err
}

func (e *selfEtcd) GetReservation(_ context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return coord.ReservationRecord{Reservation: coord.Reservation{Volume: v, Attempt: e.attempt}}, nil
}

// ofSelf is a held node whose etcd names this launch as the controller.
func ofSelf(t *testing.T) (*heldNode, *Node, *selfEtcd) {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	e := &selfEtcd{h: h, attempt: id(92)}
	h.cfg.Replication.Takeover.Attempts = e
	h.grants.say(errAway)
	n := h.start()
	who := n.Identity()
	e.set(record.Launch{Node: who.Node, Incarnation: who.Incarnation}, id(92))
	return h, n, e
}

func (e *selfEtcd) controller() record.Launch {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.launch
}

// Without the key there is no door, and AskSelf refuses.
func TestAskSelfWithoutTheKey(t *testing.T) {
	h := newHeldNode(t, nil)
	h.grants.say(errAway)
	n := h.start()
	if _, err := n.AskSelf(t.Context(), participant.Request{}); !errors.Is(err, ErrNoTakeover) {
		t.Fatalf("asked without the key: %v", err)
	}
}

// The controller of the attempt asks its own node, and the door answers as it does a session.
func TestAskSelfGoesThroughTheDoor(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	got, err := n.AskSelf(t.Context(), ask)
	if err != nil || len(got.Answer) == 0 || h.answers() != 1 {
		t.Fatalf("%+v, %v, %d answers", got, err, h.answers())
	}
	again, err := n.AskSelf(t.Context(), ask)
	if err != nil || string(again.Answer) != string(got.Answer) {
		t.Fatalf("the stored answer: %v", err)
	}
}

// Another node as the controller: the door tells this launch no more than that it is refused, and nothing is stored.
func TestAskSelfWhenThisLaunchIsNotTheController(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	if _, err := n.AskSelf(t.Context(), h.ask(n, participant.StepGate)); err == nil || h.answers() != 0 {
		t.Fatalf("answered a launch that etcd does not name: %v, %d answers", err, h.answers())
	}
}

// An emergency refuses the own ask, as it refuses a session.
func TestAskSelfInAnEmergency(t *testing.T) {
	h, n, e := ofSelf(t)
	n.emergencyBarred = func() error { return ErrEmergencyActive }
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	if r, err := n.AskSelf(t.Context(), ask); !errors.Is(err, participant.ErrEmergency) || r.Answer != nil || h.answers() != 0 {
		t.Fatalf("%+v, %v, %d answers", r, err, h.answers())
	}
}

// After the end of the door no own ask begins.
func TestAskSelfAfterTheDoorEnds(t *testing.T) {
	h, n, e := ofSelf(t)
	if err := n.EndSteps(); err != nil {
		t.Fatal(err)
	}
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	if _, err := n.AskSelf(t.Context(), ask); err == nil || h.answers() != 0 {
		t.Fatalf("asked after the end: %v, %d answers", err, h.answers())
	}
}

// A request of another cluster is refused, and nothing is stored.
func TestAskSelfRefusesAnotherCluster(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	ask.Cluster = id(77)
	if _, err := n.AskSelf(t.Context(), ask); !errors.Is(err, participant.ErrInvalid) || h.answers() != 0 {
		t.Fatalf("%v, %d answers", err, h.answers())
	}
}

// A request that no controller sends is refused, and nothing of the node is looked at.
func TestAskSelfRefusesWhatNoControllerSends(t *testing.T) {
	h, n, _ := ofSelf(t)
	if _, err := n.AskSelf(t.Context(), participant.Request{}); !errors.Is(err, participant.ErrInvalid) || h.answers() != 0 {
		t.Fatalf("%v, %d answers", err, h.answers())
	}
}

// Two own asks at once: one is BUSY, and the place is the door's.
func TestAskSelfOneAtATime(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	inside, leave := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	n.emergencyBarred = func() error {
		if calls.Add(1) == 2 {
			close(inside)
			<-leave
		}
		return nil
	}
	var first error
	var wg sync.WaitGroup
	wg.Go(func() { _, first = n.AskSelf(context.Background(), ask) })
	<-inside
	if _, err := n.AskSelf(t.Context(), ask); !errors.Is(err, participant.ErrBusy) {
		t.Fatalf("a second ask: %v", err)
	}
	close(leave)
	wg.Wait()
	if first != nil || h.answers() != 1 {
		t.Fatalf("the first: %v, %d answers", first, h.answers())
	}
}

// An ended context ends the own ask, as it ends one of a session.
func TestAskSelfEndsWithItsTime(t *testing.T) {
	h, n, e := ofSelf(t)
	ask := h.ask(n, participant.StepGate)
	e.set(e.controller(), ask.Key.Attempt)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := n.AskSelf(ctx, ask); err == nil || h.answers() != 0 {
		t.Fatalf("asked after its time: %v, %d answers", err, h.answers())
	}
}
