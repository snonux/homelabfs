package normalnode

// The steps at a real node that serves, or did: an install beside each point of a step, and the launch after it
// (T6 slices 6i-5b and 6i-6, task ad5; docs/spec/Takeover/16-the-steps-at-a-serving-node.md).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

var roleNames = map[int]string{roleA: "A", roleB: "B", roleC: "C"}

// loses takes the authority away from n, by an install of another one that fails behind the release of the roles.
func (h *heldNode) loses(n *Node) {
	h.t.Helper()
	bad := successorOf(h)
	bad.Volumes = slices.Clone(bad.Volumes)
	bad.Volumes[0].Volume = id(77) // without a floor
	// At A the view of the other one fails first, for want of a baseline.
	if err := n.repl.Install(bad); !errors.Is(err, promise.ErrIncomplete) && h.auth.Sequencer != n.repl.local || err == nil || n.repl.Installed() {
		h.t.Fatal(err)
	}
}

// stepRows are the steps of an attempt until its node is stopped, until it keeps the promise, and to the end, and a
// C2 that nothing went before.
var stepRows = [][]uint16{everyStep[:2], everyStep[:3], everyStep, everyStep[3:]}

// keepsPromise: a step of row keeps one, which from then on closes the authority by itself.
func keepsPromise(row []uint16) bool { return slices.Max(row) >= participant.StepPromise }

// A node that serves, and one that served and lost its authority, says each step. Its rights are stopped, its next
// try is refused, and so is that of the next launch, which gives the same answers.
func TestANodeThatServedStops(t *testing.T) {
	for role, name := range roleNames {
		for _, lost := range []bool{false, true} {
			for _, row := range stepRows {
				t.Run(fmt.Sprintf("%s/lost=%v/%d", name, lost, row), func(t *testing.T) {
					h, n := inRole(t, role)
					h.grants.say(nil)
					if ok, err := n.InstallAuthority(); !ok || err != nil {
						t.Fatal(ok, err)
					}
					if lost {
						h.loses(n)
					}
					h.refusesAll(n, "before", errAhead)
					h.saysEach(n, row, lost)
				})
			}
		}
	}
}

// saysEach asks n, which serves or lost its authority, for the steps of row, and then its next launch again.
func (h *heldNode) saysEach(n *Node, row []uint16, lost bool) {
	h.t.Helper()
	rights := slices.Clone(n.rights[h.hash()])
	var asks []participant.Request
	var said [][]byte
	for _, step := range row {
		ask := h.ask(n, step)
		var answer []byte
		if step == participant.StepRights {
			ask, answer = h.closes(n, 0)
		} else {
			r, err := askDoor(h.t.Context(), n.takeover.door, ask)
			if err != nil {
				h.t.Fatal(stepNames[step], err)
			}
			answer = r.Answer
		}
		asks, said = append(asks, ask), append(said, answer)
		for _, right := range rights {
			if _, err := right.Admit(); err == nil {
				h.t.Fatalf("%s is given behind %s", right.Domain().Kind, stepNames[step])
			}
		}
	}
	if n.repl.Installed() == lost {
		h.t.Fatal("a step changed what is installed")
	}
	reason, refused := HeldGates, participant.ErrGatesStopped
	if keepsPromise(row) {
		reason, refused = HeldClosed, promise.ErrClosed
	}
	if lost {
		if ok, err := n.InstallAuthority(); ok || !errors.Is(err, refused) {
			h.t.Fatal(ok, err)
		}
	} else {
		h.tells(n, "it answered", reason)
	}
	h.nextLaunch(n, reason, asks, said)
}

// restarted ends n and starts its next launch over the same disks.
func (h *heldNode) restarted(n *Node) *Node {
	h.t.Helper()
	if err := n.Close(); err != nil {
		h.t.Fatal(err)
	}
	roles := *h.cfg.Replication.Roles
	roles.Journals = NewSharedJournals(roles.Journals.(*SharedJournals).backend, sharedLimits)
	h.cfg.Replication.Roles = &roles
	return h.start()
}

// nextLaunch ends n and starts it again: it is held for reason, and says again what n said.
func (h *heldNode) nextLaunch(n *Node, reason string, asks []participant.Request, said [][]byte) {
	h.t.Helper()
	next := h.restarted(n)
	h.held(next, reason, FloorComplete)
	for i, ask := range asks {
		if r, err := askDoor(h.t.Context(), h.steps(next), ask); err != nil || !bytes.Equal(r.Answer, said[i]) {
			h.t.Fatalf("%s at the next launch: %v", stepNames[ask.Key.Code], err)
		}
	}
}

// Beside each point of a step an install of the successor finds that the step runs, and one of the same
// authority finds that or the stop. Neither changes what is installed or the answer. Behind the step the same
// authority stays refused and installed, and the successor gets in. Behind a promise that is only one with its
// counters: another one is refused, by the floor.
func TestAnInstallAtEachPointOfAStep(t *testing.T) {
	for role, name := range roleNames {
		for _, step := range everyStep {
			t.Run(name+stepNames[step], func(t *testing.T) {
				for at := 1; ; at++ {
					if points := installBeside(t, role, step, at); at > points {
						if points < 8 {
							t.Fatalf("a step of %d points", points)
						}
						return
					}
				}
			})
		}
	}
}

// installBeside tries the installs at the at-th point of a step, and says how many the step has: the last look
// before its first effect, and each step of the disk.
func installBeside(t *testing.T, role int, step uint16, at int) (points int) {
	t.Helper()
	h, n, disk := servesOn(t, role)
	reason, successor := HeldGates, successorOf(h)
	if keepsPromise([]uint16{step}) {
		reason = HeldClosed
		successor.Volumes = slices.Clone(successor.Volumes)
		successor.Volumes[0].Epoch = 5
	}
	stays := func(when string) {
		t.Helper()
		if hash, ok := n.repl.installedHash(); !ok || hash != h.hash() {
			t.Errorf("point %d, %s: another authority is installed, or none", at, when)
		}
	}
	beside := func() {
		if points++; points != at {
			return
		}
		if err := n.repl.Install(h.auth); !errors.Is(err, participant.ErrAsked) && !errors.Is(err, participant.ErrGatesStopped) && !errors.Is(err, promise.ErrClosed) {
			t.Errorf("point %d, the same authority: %v", at, err)
		}
		if err := n.repl.Install(successor); !errors.Is(err, participant.ErrAsked) {
			t.Errorf("point %d, the successor: %v", at, err)
		}
		stays("beside the step")
	}
	hook := func(string) error { beside(); return nil }
	disk.step.Store(&hook)
	if err := h.besideTheGate(n, h.ask(n, step), beside); err != nil {
		t.Fatalf("point %d: the step: %v", at, err)
	}
	disk.step.Store(nil)
	if err := n.repl.Install(h.auth); !errors.Is(err, participant.ErrGatesStopped) { // the stored answer is looked at first
		t.Fatalf("point %d, behind the step: %v", at, err)
	}
	if reason == HeldClosed && role != roleA {
		if err := n.promises.Closed(successorOf(h)); !errors.Is(err, promise.ErrClosed) {
			t.Fatalf("point %d, a successor below the promise: %v", at, err)
		}
	}
	stays("behind the step")
	h.tells(n, "behind the step", reason)
	if role != roleA { // the view of a successor is a new one there, which this test has no baseline for
		h.succeeds(n, successor)
	}
	return points
}

// succeeds installs the successor next at n, which brings its steps.
func (h *heldNode) succeeds(n *Node, next record.NormalAuthority) {
	h.t.Helper()
	if err := n.repl.Install(next); err != nil {
		h.t.Fatal("the successor behind the step: ", err)
	}
	if hash, err := record.NormalAuthorityHash(next); err != nil || n.takeover.known != hash {
		h.t.Fatal("not the steps of the successor", err)
	}
}

// A D4 at B at each message of a write of A's own, whose memory is B: only tests build that. Once B has taken
// the slot it is said to be lost, and before that nothing was pending. No acceptance goes out behind the answer.
func TestD4AtBAtEachMessageOfAnOwnWrite(t *testing.T) {
	said := map[participant.RAM]int{}
	for at := 1; ; at++ {
		w := newOwnStop(t, at)
		w.net.open(roleA, roleB)
		w.net.open(roleA, roleC)
		w.net.refuse.set(w.message)
		_, _ = w.own("own") // a stopped B says no more, so it can stay open
		w.net.settle()
		if w.seen.Load() < int64(at) {
			break
		}
		if err := <-w.told; err != nil {
			t.Fatalf("message %d: %v", at, err)
		}
		w.mu.Lock()
		if w.mark < 0 || len(w.answers) != w.mark {
			t.Fatalf("message %d: B sent %d acceptances, %d of them before its answer", at, len(w.answers), w.mark)
		}
		if want := map[bool]participant.RAM{true: participant.RAMLost, false: participant.RAMEmpty}[w.held]; w.ram != want || len(w.answers) > 0 && !w.held {
			t.Fatalf("message %d: B holds a slot %v, sent %d acceptances and says %v", at, w.held, len(w.answers), w.ram)
		}
		said[w.ram]++
		w.mu.Unlock()
	}
	if t.Log(said); said[participant.RAMEmpty] == 0 || said[participant.RAMLost] < 3 {
		t.Fatal("not on both sides of the slot")
	}
}

// ownStop is a world in which B is asked for a D4 at the at-th message between it and A.
type ownStop struct {
	*runWorld
	at   int
	seen atomic.Int64
	door *participant.Door
	told chan error

	mu      sync.Mutex
	answers [][]byte // the acceptances of B
	mark    int      // how many when its answer to D4 was begun, -1 before
	held    bool     // B had a slot then
	ram     participant.RAM
}

func newOwnStop(t *testing.T, at int) *ownStop {
	t.Helper()
	w := &ownStop{runWorld: newRunWorldWith(t, 9850, func(_ int, c *RoleConfig) { withRunRights(c) }), at: at, told: make(chan error, 1), mark: -1}
	b, disk := w.nodes[roleB].r, newStoreDisk(t, vfs.Config{})
	store, err := participant.OpenStore(t.Context(), disk, w.authority.Cluster, b.local.Node)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	hook := func(string) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.mark < 0 {
			w.mark, w.held = len(w.answers), b.roles.partners.Holds(b.hash)
		}
		return nil
	}
	disk.step.Store(&hook)
	if w.door, err = participant.NewDoor(func() error { return nil }, attemptsOf{w.authority}, gcWait); err != nil {
		t.Fatal(err)
	}
	ledger := (&Node{repl: b}).ledgerFor(w.authority, b.local)
	if err := w.door.Open(participant.Config{Self: b.local, Store: store, Promises: keptPromises{}, Revision: func() uint64 { return w.authority.RegistryRevision },
		Closures: []participant.Closure{{Authority: w.authority, Rights: b.roles.rights[b.hash], Ledger: ledger}}}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	return w
}

// message runs before a message goes out.
func (w *ownStop) message(f transport.Frame) error {
	b, a := w.nodes[roleB].launch.Node, w.nodes[roleA].launch.Node
	if f.Source != b && f.Destination != b || f.Source != a && f.Destination != a {
		return nil
	}
	if w.seen.Add(1) == int64(w.at) {
		w.stop()
	}
	if ref, err := record.NormalReference(f.Body); f.Source == b && f.Kind == transport.Data && err == nil && ref.Kind == record.NormalAcceptanceKind {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.answers = append(w.answers, f.Body)
	}
	return nil
}

func (w *ownStop) stop() {
	b := w.nodes[roleB].r
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		got, err := askDoor(context.Background(), w.door, participant.Request{Cluster: w.authority.Cluster, Key: transition.Key{Attempt: id(90), Code: participant.StepPreserve, Instance: b.local.Node},
			To: b.local, Trigger: transition.TriggerSequencer, Closes: []participant.Close{{Predecessor: b.hash}}})
		var a participant.Answer
		if err == nil {
			a, err = participant.DecodeAnswer(got.Answer)
		}
		if err == nil {
			w.mu.Lock()
			w.ram = a.Results[0].RAM
			w.mu.Unlock()
		}
		w.told <- err
	}()
	for _, r := range b.roles.rights[b.hash] {
		select {
		case <-r.Stopped():
		case <-ended: // it says why
		}
	}
}
