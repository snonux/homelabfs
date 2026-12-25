package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// Review of the text of T6 slice 6i (docs/spec/Takeover/16-the-steps-at-a-serving-node.md, 4fb885cc). Each
// test shows what the code does today where a rule of that part decides. It passes while that is so.

// Part 16: an install that finds a step running is refused and does not wait itself. Today it waits: its first look
// at the stored answers takes the lock that the step holds over its syncs, and it comes before the door.
func TestReviewT66iShowsAnInstallThatWaitsForTheDisk(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	root := h.answersOn(n)
	root.mu.Lock()
	root.hang = true
	root.mu.Unlock()
	asked := make(chan error, 1)
	go func() {
		_, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate))
		asked <- err
	}()
	<-root.hangs
	if _, err := n.takeover.door.Shut(); !errors.Is(err, participant.ErrAsked) {
		t.Fatal(err) // the door itself does not wait
	}
	tried := make(chan error, 1)
	go func() { _, err := n.InstallAuthority(); tried <- err }()
	select {
	case err := <-tried:
		t.Errorf("CURED? the install came back with %v; turn this test round", err)
		tried <- err
	case <-time.After(300 * time.Millisecond):
	}
	close(root.let)
	if err := <-asked; err != nil {
		t.Fatal(err)
	}
	if err := <-tried; !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatal(err)
	}
}

// Part 16 gives an ask an end and says what a step does that runs then. It does not say that none may begin
// after it. Today one does: the controller has given up, and the gates stop, with a stored answer.
func TestReviewT66iShowsAStepThatBeginsAfterItsTime(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	door, stopped := h.steps(n), 0
	for i := range byte(20) {
		r := h.ask(n, participant.StepGate)
		r.Key.Attempt = id(100 + i)
		over, end := context.WithCancel(t.Context())
		end()
		if _, err := askDoor(over, door, r); err == nil {
			stopped++
		}
	}
	if stopped == 0 {
		t.Fatal("CURED? no step began after the end of its ask; turn this test round")
	}
	t.Logf("%d of 20 asks were over before they came, and were answered; %d answers stored", stopped, h.answersStored(n))
}

func (h *heldNode) answersStored(n *Node) int {
	stored := 0
	for _, a := range n.takeover.answers.Traces() {
		stored += len(a.Steps)
	}
	return stored
}

// Part 16 refuses C1 and C2 "at a serving node" in slice 6i-5. A node that served this very authority in this
// launch and then lost it to an install that failed is a held one, and it answers them.
func TestReviewT66iShowsAPromiseAtANodeThatServed(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	n := h.start()
	if !n.repl.Installed() {
		t.Fatal("does not serve")
	}
	other := successorOf(h)
	other.Volumes = slices.Clone(other.Volumes)
	other.Volumes[0].Volume = id(77) // without a floor, so its install fails
	if err := n.repl.Install(other); err == nil || n.repl.Installed() {
		t.Fatal(err)
	}
	if err := n.knowClosure(h.auth); err != nil { // as the next try of the daemon does, if anything holds it
		t.Fatal(err)
	}
	r := h.ask(n, participant.StepPromise)
	if _, err := askDoor(t.Context(), n.takeover.door, r); err != nil {
		t.Fatalf("CURED? %v; turn this test round", err)
	}
}
