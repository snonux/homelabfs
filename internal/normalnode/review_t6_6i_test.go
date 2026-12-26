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

// Finding 67, cured with C69 and turned round: an install does not wait for a step at a disk that hangs. Its first
// look at the stored answers took the lock that the step holds over its syncs, before it came to the door.
func TestReviewT66iAnInstallWaitsForNoDisk(t *testing.T) {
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
	for _, err := range []error{h.triedAtOnce(n), n.repl.Install(h.auth)} {
		if !errors.Is(err, participant.ErrGatesStopped) {
			t.Fatal(err) // it is stopped already, whether its answer gets stored or not
		}
	}
	if err := n.repl.Install(successorOf(h)); !errors.Is(err, participant.ErrAsked) {
		t.Fatal(err) // nothing stopped that one, and a step runs
	}
	close(root.let)
	if err := <-asked; err != nil {
		t.Fatal(err)
	}
	if err := h.triedAtOnce(n); !errors.Is(err, participant.ErrGatesStopped) || errors.Is(err, participant.ErrGatesUnanswered) {
		t.Fatal(err)
	}
}

// triedAtOnce is a try of InstallAuthority that may wait for no step.
func (h *heldNode) triedAtOnce(n *Node) error {
	h.t.Helper()
	tried := make(chan error, 1)
	go func() { _, err := n.InstallAuthority(); tried <- err }()
	select {
	case err := <-tried:
		return err
	case <-time.After(gcWait / 6):
		h.t.Fatal("the install waits for the step")
	}
	panic("unreachable")
}

// Finding 66, cured with C67 and turned round: no step begins after the end of its ask. The controller has
// given up, so nothing stops, nothing is stored, and a stored answer is not given either.
func TestReviewT66iNoStepBeginsAfterItsTime(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	door := h.steps(n)
	over, end := context.WithCancel(t.Context())
	end()
	for round := range 2 {
		for i := range byte(20) {
			r := h.ask(n, participant.StepGate)
			r.Key.Attempt = id(100 + i)
			if resp, err := askDoor(over, door, r); err == nil || resp.Answer != nil {
				t.Fatalf("an answer after the end: %v", resp)
			}
		}
		if stored := h.answersStored(n); stored != round || len(n.takeover.answers.Traces()) != round {
			t.Fatalf("round %d: %d answers, %+v", round, stored, n.takeover.answers.Traces())
		}
		r := h.ask(n, participant.StepGate)
		r.Key.Attempt = id(100)
		if _, err := askDoor(t.Context(), door, r); err != nil { // in its time, so the next round finds it stored and known
			t.Fatal(err)
		}
	}
}

func (h *heldNode) answersStored(n *Node) int {
	stored := 0
	for _, a := range n.takeover.answers.Traces() {
		stored += len(a.Steps)
	}
	return stored
}

// Finding 68, cured with C70 and turned round twice: a node that served this very authority in this launch and then
// lost it to an install that failed is a held one, but it granted and wrote. Until its roles had the rights of its
// steps it kept no promise about it. Since slice 6i-6 it does, and closes what it had (TestANodeThatServedStops).
func TestReviewT66iAPromiseAtANodeThatServed(t *testing.T) {
	h, n := inRole(t, roleC) // with journals: without them no node closes a right
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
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
	if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepPromise)); err != nil {
		t.Fatal(err)
	}
	h.closes(n, 0)
}
