package normalnode

// C1 and C2 at a node that serves: the power goes between the promise, the close and the answer, and what a
// successor finds behind them (T6 slice 6i-6, task ad5; docs/spec/Takeover/16-the-steps-at-a-serving-node.md).

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// leftBehind is what the next launch finds on the control disk of a node: a stored answer, and a kept promise.
type leftBehind struct{ answered, promised bool }

func (h *heldNode) leaves(n *Node, disk *gcDisk) (out leftBehind) {
	h.t.Helper()
	gates, err := participant.Look(h.t.Context(), disk, id(1), n.Identity().Node)
	if err != nil {
		h.t.Fatal(err)
	}
	store, err := promise.Open(h.t.Context(), disk, promise.Config{Cluster: h.auth.Cluster, Generation: h.auth.RecoveryGeneration})
	if err != nil {
		h.t.Fatal(err)
	}
	shut := store.Shut(h.auth)
	if shut != nil && !errors.Is(shut, promise.ErrClosed) {
		h.t.Fatal(shut)
	}
	return leftBehind{errors.Is(gates.Held(h.hash()), participant.ErrGatesStopped), shut != nil}
}

// The power goes at each step of the control disk while A, B or C keeps its promise and stores its answer, C1 or C2,
// or only the process ends there, so that what was not synced may stay. Whoever got the answer finds both there. The
// promise comes first, so an answer is never there without it. The rights are stopped at each point, and the status
// says nothing that the next start does not find.
func TestTheEndBetweenPromiseCloseAndAnswer(t *testing.T) {
	saw := map[string]int{}
	for role := range roleNames {
		for _, step := range promiseSteps {
			for _, power := range []bool{true, false} {
				for at := 1; endsAt(t, role, step, at, power, saw); at++ {
				}
			}
		}
	}
	if t.Log(saw); len(saw) < 5 {
		t.Fatal("not each kind of end was seen")
	}
}

// endsAt asks for one step whose control disk fails from its at-th change on, and says whether there is such a one.
func endsAt(t *testing.T, role int, step uint16, at int, power bool, saw map[string]int) bool {
	t.Helper()
	h, n, disk := servesOn(t, role)
	seen := 0
	hook := func(string) error {
		if seen++; seen >= at {
			return errInjected
		}
		return nil
	}
	disk.step.Store(&hook)
	_, err := askDoor(t.Context(), n.takeover.door, h.ask(n, step))
	where := fmt.Sprintf("%s%s, power %v, point %d", roleNames[role], stepNames[step], power, at)
	for _, r := range n.rights[h.hash()] {
		if _, err := r.Admit(); err == nil {
			t.Fatalf("%s: %s is given", where, r.Domain().Kind)
		}
	}
	status := n.AdminTakeover().Stopped
	if status == nil {
		t.Fatalf("%s: the status says nothing", where)
	}
	disk.step.Store(nil)
	if power {
		disk.Crash()
	} else if err := n.takeover.answers.Close(); err != nil { // its lock goes with the process
		t.Fatal(err)
	}
	left := h.leaves(n, disk)
	wrong := err == nil && left != leftBehind{true, true} || left.answered && !left.promised
	switch status.Reason {
	case HeldClosed:
		wrong = wrong || !left.promised
	case HeldStoreFailed: // only the disk knows
	default:
		wrong = true
	}
	if wrong {
		t.Fatalf("%s: answered %v, the status said %s, and the next start finds %+v", where, err, status.Reason, left)
	}
	saw[fmt.Sprintf("told=%v %s %+v", err == nil, status.Reason, left)]++
	return seen >= at
}
