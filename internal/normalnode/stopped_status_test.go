package normalnode

// The status of a stopped node that has an authority (C72, T6 slice 6i-5b, task ad5;
// docs/spec/Takeover/15-the-status-of-a-takeover.md, "A stopped node that serves").

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// serves is inRole with the authority installed, and its answers on a disk that a test commands.
func serves(t *testing.T, role int) (*heldNode, *Node, *hungRoot) {
	t.Helper()
	h, n := inRole(t, role)
	root := h.answersOn(n)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	h.tells(n, "it serves", "")
	return h, n, root
}

// tells: the status names reason for the installed authority, none for "", with an error and what ends it,
// and does not call the node one without an authority.
func (h *heldNode) tells(n *Node, when, reason string) {
	h.t.Helper()
	if s := n.AdminNotInstalled(); s != nil {
		h.t.Fatalf("%s: not installed: %+v", when, s)
	}
	switch s := n.AdminTakeover().Stopped; {
	case s == nil:
		if reason != "" {
			h.t.Fatalf("%s: nothing is stopped, want %s", when, reason)
		}
	case s.Reason != reason || s.Error == "" || s.Needs != needsOf(reason, "", roleOf(h.auth, n.repl.local.Node), nil):
		h.t.Fatalf("%s: %+v, want %s", when, s, reason)
	}
}

// Each step at each role: nothing before it, GATES_STOPPED_UNANSWERED while its answer is being stored, which
// the status does not wait for, and GATES_STOPPED from then on. A successor ends it.
func TestAStoppedNodeThatServesSaysSo(t *testing.T) {
	for role, name := range map[int]string{roleA: "A", roleB: "B", roleC: "C"} {
		for _, step := range []uint16{participant.StepGate, participant.StepPreserve} {
			t.Run(name+stepNames[step], func(t *testing.T) {
				h, n, root := serves(t, role)
				root.mu.Lock()
				root.hang = true
				root.mu.Unlock()
				let := sync.OnceFunc(func() { close(root.let) })
				t.Cleanup(let) // before the node closes, which waits for the step
				told := make(chan error, 1)
				go func() {
					_, err := askDoor(t.Context(), n.takeover.door, h.ask(n, step))
					told <- err
				}()
				select {
				case <-root.hangs:
				case err := <-told:
					t.Fatal("no answer was stored: ", err)
				}
				h.tells(n, "the answer is being stored", HeldUnanswered)
				let()
				if err := <-told; err != nil {
					t.Fatal(err)
				}
				h.tells(n, "it answered", HeldGates)
				if role == roleA {
					return // the view of a successor is a new one there, which this test has no baseline for
				}
				if err := n.repl.Install(successorOf(h)); err != nil {
					t.Fatal(err)
				}
				h.tells(n, "the successor is here", "")
			})
		}
	}
}

// An answer whose write ended uncertainly may be there after a restart, so no restart is promised to open
// anything. One that was stored before stays: it says more.
func TestAStoppedNodeWithAnUncertainAnswer(t *testing.T) {
	for _, before := range []bool{false, true} {
		h, n, root := serves(t, roleC)
		want := HeldStoreFailed
		if before {
			want = HeldGates
			if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepGate)); err != nil {
				t.Fatal(err)
			}
		}
		ask := h.ask(n, participant.StepPreserve)
		root.fail = ask.Key.Attempt.String()
		if _, err := askDoor(t.Context(), n.takeover.door, ask); !errors.Is(err, participant.ErrFailed) {
			t.Fatalf("answered before %v: %v", before, err)
		}
		h.tells(n, "the write failed", want)
	}
}

// A store of answers that failed at a node that nothing stopped stops nothing, and is no reason.
func TestAFailedStoreStopsNothingByItself(t *testing.T) {
	h, n, _ := serves(t, roleC)
	if err := n.takeover.answers.Close(); err != nil {
		t.Fatal(err)
	}
	if n.takeover.answers.Held(h.hash()) == nil {
		t.Fatal("a closed store knows its answers")
	}
	h.tells(n, "nobody asked", "")
}

// A kept promise decides, with an answer or without: no restart helps. The door of the node keeps none
// before slice 6i-6, so this one does it in its place, over the same steps.
func TestAStoppedNodeThatKeptAPromise(t *testing.T) {
	for _, step := range []uint16{participant.StepPromise, participant.StepRights} {
		h, n, root := serves(t, roleC)
		steps, err := n.stepsUnder(h.auth, h.hash())
		if err != nil {
			t.Fatal(err)
		}
		door, err := participant.NewDoor(func() error { return nil }, &attemptsOver{h}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if err := door.Open(steps, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		ask := h.ask(n, step)
		root.fail = ask.Key.Attempt.String()
		if _, err := askDoor(t.Context(), door, ask); !errors.Is(err, participant.ErrFailed) {
			t.Fatal(err)
		}
		if err := n.promises.Shut(h.auth); !errors.Is(err, promise.ErrClosed) {
			t.Fatal(err)
		}
		h.tells(n, "the promise is kept", HeldClosed)
	}
}

// A node that lost its authority is told in not_installed, and its status has no second place for it.
func TestAHeldNodeHasNoStoppedAuthority(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.grants.say(errAway)
	n := h.start()
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if _, err := n.InstallAuthority(); !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatal(err)
	}
	if s := n.AdminTakeover(); s.Stopped != nil || n.AdminNotInstalled().Reason != HeldGates {
		t.Fatalf("%+v", s.Stopped)
	}
	if _, ok := n.repl.installedHash(); ok || n.takeover.known == (record.Hash{}) {
		t.Fatal("it is not a held node")
	}
}

// Every text that sends a person to a restart says at the node of A and B that it brings neither back (C87), also
// the one of an attempt, which does not know what its node was. No other text says so.
func TestEachTextWithARestartSaysWhatItDoesNotBringBack(t *testing.T) {
	for _, reason := range []string{HeldNoAuthority, HeldFile, HeldClosed, HeldGates, HeldUnanswered, HeldAnswer, HeldAsked, HeldInstalling, HeldRetired, HeldQuarantined,
		HeldStoreFailed, HeldGeneration, HeldEarlierData, HeldStartupFloor, HeldEmergency, HeldOther, HeldEarlierLaunch} {
		plain := heldNeeds(reason, "")
		names := strings.Contains(strings.ReplaceAll(plain, "no restart helps", ""), "restart")
		for _, role := range []string{"A", "B"} {
			if got := needsOf(reason, "", role, nil); names != strings.Contains(got, "no restart makes it "+role+" again") || !strings.HasPrefix(got, plain) {
				t.Errorf("%s at %s: %q", reason, role, got)
			}
		}
		if got := needsOf(reason, "", "", nil); got != plain {
			t.Errorf("%s at C: %q", reason, got)
		}
	}
	for _, reason := range []uint16{record.StepPersonUncertain, record.StepPersonStoreFailed} {
		if got := participant.Needs(record.StepRefusal{Verdict: record.StepPerson, Reason: reason}); !strings.Contains(got, "restart this daemon") || !strings.Contains(got, "makes no node A or B again") {
			t.Errorf("reason %d: %q", reason, got)
		}
	}
}

// The section of part 15 has every reason that these tests saw, and says that a restart helps where the status does.
func TestTheReasonsOfAStoppedNodeAreInTheSpec(t *testing.T) {
	doc, err := os.ReadFile("../../docs/spec/Takeover/15-the-status-of-a-takeover.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(doc), "\n## A stopped node that serves\n")
	if section, _, _ = strings.Cut(section, "\n## "); !ok {
		t.Fatal("the section is gone")
	}
	for reason, restart := range map[string]bool{HeldGates: false, HeldUnanswered: true, HeldStoreFailed: true, HeldClosed: false, HeldEarlierLaunch: false} {
		_, row, ok := strings.Cut(section, "\n| `"+reason+"` | ")
		row, _, _ = strings.Cut(row, "\n")
		if !ok || strings.Contains(strings.ReplaceAll(row, "no restart helps", ""), "restart") != restart {
			t.Errorf("%s: %q", reason, row)
		}
	}
}
