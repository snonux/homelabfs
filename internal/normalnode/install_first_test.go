package normalnode

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// An install that waits goes first (T6 slice 6i-3, C39 and C69, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The place, and who goes first").

// A C1 is at the disk with its promise, so it holds the lock of the promise store. The try of the node,
// which completes the startup floor too, comes back at once.
func TestAnInstallWaitsForNoPromise(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	h.grants.say(nil)
	root := h.promisesOn(n)
	root.mu.Lock()
	root.hang = true
	root.mu.Unlock()
	told := make(chan error, 1)
	go func() {
		_, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepPromise))
		told <- err
	}()
	<-root.hangs
	err := h.triedAtOnce(n)
	if held, _ := n.Held(); !errors.Is(err, participant.ErrGatesStopped) || !errors.Is(err, participant.ErrAsked) || held.Reason != HeldUnanswered {
		t.Fatalf("%v, held for %s", err, held.Reason)
	}
	close(root.let)
	if err := <-told; err != nil {
		t.Fatal(err)
	}
	if err := h.triedAtOnce(n); !errors.Is(err, promise.ErrClosed) || errors.Is(err, participant.ErrAsked) {
		t.Fatal(err)
	}
}

// promisesOn gives n a promise store, with its floor, on a disk that a test commands.
func (h *heldNode) promisesOn(n *Node) *hungRoot {
	h.t.Helper()
	alone(h.t, n)
	disk, err := vfs.NewOS(h.t.Context(), h.t.TempDir())
	if err != nil {
		h.t.Fatal(err)
	}
	root := &hungRoot{Root: disk, hangs: make(chan struct{}), let: make(chan struct{})}
	if n.promises, err = promise.Open(h.t.Context(), root, promise.Config{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration}); err != nil {
		h.t.Fatal(err)
	}
	if err := n.completeFloor(h.t.Context(), h.auth); err != nil {
		h.t.Fatal(err)
	}
	n.takeover.installed(record.Hash{})
	n.rightsMu.Lock()
	n.rights = nil // those of before promise to the store of before
	n.rightsMu.Unlock()
	if err := n.knowClosure(h.auth); err != nil {
		h.t.Fatal(err)
	}
	return root
}

// promisable starts a node that waited for etcd, and has the floor to take a promise.
func (h *heldNode) promisable() *Node {
	h.t.Helper()
	h.grants.say(errAway)
	n := h.start()
	h.grants.say(nil)
	if err := n.completeFloor(h.t.Context(), h.auth); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// A node whose authority a stored answer holds tries to install it again and again, by both ways. None
// of these tries has a chance, so no controller may ever hear of them.
func TestAnInstallWithoutAChanceKeepsNobodyOut(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.promisable()
	door, ask := h.steps(n), h.ask(n, participant.StepGate)
	if _, err := askDoor(t.Context(), door, ask); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() {
			for ctx.Err() == nil {
				err := error(nil)
				if i == 0 {
					_, err = n.InstallAuthority()
				} else {
					err = n.repl.Install(h.auth)
				}
				if !errors.Is(err, participant.ErrGatesStopped) {
					t.Errorf("installed over an answer: %v", err)
				}
			}
		})
	}
	for range 2000 {
		if _, err := askDoor(ctx, door, ask); err != nil {
			t.Errorf("asked beside them: %v", err)
			break
		}
	}
	stop()
	wg.Wait()
}

// Only the step is in the way of a node that has another authority on its disk now. Its try, which finds
// the promise store taken, goes first from then on, for two of its pauses.
func TestATryThatFindsThePromisesTakenGoesFirst(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Minute})
	h.grants.say(errAway)
	h.cfg.Transport.Timeout = 300 * time.Millisecond
	n := h.start()
	n.takeover.next = time.Time{}
	h.grants.say(nil)
	root := h.promisesOn(n)
	n.takeover.floor = nil
	root.mu.Lock()
	root.hang = true
	root.mu.Unlock()
	told, ask := make(chan error, 1), h.ask(n, participant.StepPromise)
	go func() { _, err := askDoor(t.Context(), h.steps(n), ask); told <- err }()
	<-root.hangs
	if err := <-told; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	held, err := n.installOrHold(t.Context(), successorOf(h))
	if why, _ := n.Held(); !held || !errors.Is(err, participant.ErrAsked) || why.Reason != HeldAsked {
		t.Fatalf("%v, held for %s", err, why.Reason)
	}
	close(root.let)
	for end := time.Now().Add(gcWait); n.promises.Shut(h.auth) == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no promise")
		}
	}
	time.Sleep(2 * n.askTime)
	if _, err := askDoor(t.Context(), n.takeover.door, ask); !errors.Is(err, participant.ErrInstalling) {
		t.Fatalf("asked before its next try: %v", err)
	}
	if _, err := n.installOrHold(t.Context(), successorOf(h)); !errors.Is(err, promise.ErrClosed) || errors.Is(err, participant.ErrAsked) { // by that promise
		t.Fatal(err)
	}
	if err := n.knowClosure(h.auth); err != nil {
		t.Fatal(err)
	}
	if _, err := askDoor(t.Context(), n.takeover.door, ask); err != nil {
		t.Fatalf("an install without a chance keeps it out: %v", err)
	}
}

// Two installs at once: the one that comes second says so by a name of its own, and leaves no mark.
func TestAnInstallMeetsAnother(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.promisable()
	done, err := n.takeover.door.Shut(record.Hash{1})
	if err != nil {
		t.Fatal(err)
	}
	n.takeover.installed(record.Hash{}) // so it wants to put its steps behind the door as well
	if err := h.triedAtOnce(n); !errors.Is(err, participant.ErrOtherInstall) || errors.Is(err, participant.ErrAsked) {
		t.Fatal(err)
	}
	h.held(n, HeldInstalling, FloorComplete)
	done(false)
	if err := n.knowClosure(h.auth); err != nil {
		t.Fatal(err)
	}
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
}

// A successor that the floor closes comes to the door with an I3, again and again, beside asks. It has no
// chance, so it leaves no mark.
func TestAnI3WithoutAChanceLeavesNoMark(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.promisable()
	door, first := h.steps(n), h.ask(n, participant.StepPromise)
	if _, err := askDoor(t.Context(), door, first); err != nil {
		t.Fatal(err)
	}
	calls := 0
	n.emergencyBarred = func() error {
		if calls++; calls == 2 { // the place is taken
			if err := n.repl.Install(successorOf(h)); !errors.Is(err, participant.ErrAsked) {
				t.Errorf("beside a step: %v", err)
			}
		}
		return nil
	}
	for range 2 {
		if _, err := askDoor(t.Context(), door, first); err != nil {
			t.Fatal(err)
		}
	}
	if calls < 4 {
		t.Fatal(calls)
	}
}

// The install of an I3 leaves its mark beside a step, and that step stops the gates under the very authority.
// Its next try is refused before the door, and takes the mark back.
func TestAnI3TakesItsMarkBack(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.promisable()
	door, ask := h.steps(n), h.ask(n, participant.StepGate)
	calls := 0
	n.emergencyBarred = func() error {
		if calls++; calls == 2 { // the place is taken, and nothing has stopped yet
			if err := n.repl.Install(h.auth); !errors.Is(err, participant.ErrAsked) {
				t.Errorf("beside a step: %v", err)
			}
		}
		return nil
	}
	if _, err := askDoor(t.Context(), door, ask); err != nil {
		t.Fatal(err)
	}
	if _, err := askDoor(t.Context(), door, ask); !errors.Is(err, participant.ErrInstalling) {
		t.Fatalf("before the install that waits: %v", err)
	}
	if err := n.repl.Install(h.auth); !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatal(err)
	}
	if _, err := askDoor(t.Context(), door, ask); err != nil {
		t.Fatal(err)
	}
}

// The own try of a node that meets a step only at the door leaves the mark of the own try (C80): an I3 of the
// same authority that is given up does not take it back, and the node's next try that is refused does.
func TestTheOwnTryHasItsOwnMarkAtTheDoor(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.promisable()
	other := h.ask(n, participant.StepGate)
	other.To.Incarnation = id(99) // refused, so it stops nothing
	by, err := record.NormalAuthorityHash(h.auth)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.besideTheGate(n, other, func() {
		if held, err := n.installOrHold(t.Context(), h.auth); !held || !errors.Is(err, participant.ErrAsked) {
			t.Errorf("beside a step: held %v, %v", held, err)
		}
	})
	n.takeover.door.GiveUp(by)
	if _, err := askDoor(t.Context(), h.steps(n), other); !errors.Is(err, participant.ErrInstalling) {
		t.Fatalf("the I3 took the mark back: %v", err)
	}
	h.grants.say(errAway)
	if _, err := n.InstallAuthority(); err == nil || errors.Is(err, participant.ErrAsked) {
		t.Fatal(err)
	}
	if _, err := askDoor(t.Context(), h.steps(n), other); err == nil || errors.Is(err, participant.ErrInstalling) {
		t.Fatalf("a try without a chance keeps it out: %v", err)
	}
}
