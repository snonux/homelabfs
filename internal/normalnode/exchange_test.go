package normalnode

// The exchange of the takeover steps at an install, and the one set of rights (T6 slice 6i-5a, task ad5;
// docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "The door of a serving node").

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// inRole is a daemon's node with roles and shared journals. It waits for etcd, and its authority, which it has
// found on its disk, gives this very launch the role.
func inRole(t *testing.T, role int) (*heldNode, *Node) {
	t.Helper()
	return inRoleOn(t, role, nil)
}

// servesOn is inRole with the authority installed, and with its promises and its answers on one disk that a test
// commands and that loses at a crash what is not synced.
func servesOn(t *testing.T, role int) (*heldNode, *Node, *gcDisk) {
	t.Helper()
	disk := newStoreDisk(t, vfs.Config{})
	h, n := inRoleOn(t, role, disk)
	alone(t, n)
	h.answersAt(n, disk)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	return h, n, disk
}

func inRoleOn(t *testing.T, role int, promises promise.Root) (*heldNode, *Node) {
	t.Helper()
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	h.cfg.Replication.Promises.root = promises
	h.cfg.Replication.AuthorityFile = filepath.Join(t.TempDir(), "authority")
	h.cfg.Replication.Roles = &RoleConfig{Committed: StoreBaseline{Store: roleStore(t, h.auth), Exclusive: new(sync.Mutex), Limits: storeLimits, MaxBytes: 1 << 20},
		Trust: allowChecks{}, Journals: NewSharedJournals(newSyncDisk(t), sharedLimits), Carrier: carrier{}, Journal: id(60), PermissionView: id(77), Budget: viewBudget(t), Limits: simLimits}
	h.grants.say(errAway)
	n := h.start()
	h.take(n, role)
	if ok, err := n.InstallAuthority(); ok || !errors.Is(err, ErrPromiseStartup) {
		t.Fatal(ok, err)
	}
	h.steps(n)
	return h, n
}

// take writes the authority file of h anew, with the launch of n in its role.
func (h *heldNode) take(n *Node, role int) {
	h.t.Helper()
	switch role {
	case roleA:
		h.change(func(a *record.NormalAuthority) { a.Sequencer = n.repl.local })
		h.change(func(a *record.NormalAuthority) { a.OwnerPartner = record.Launch{Node: id(4), Incarnation: id(40)} })
	case roleB:
		h.change(func(a *record.NormalAuthority) { a.OwnerPartner = n.repl.local })
	}
	raw, err := record.EncodeNormalAuthority(h.auth)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *heldNode) hash() record.Hash {
	h.t.Helper()
	hash, err := record.NormalAuthorityHash(h.auth)
	if err != nil {
		h.t.Fatal(err)
	}
	return hash
}

// errAhead stands for a participant.RevisionAhead in refusesAll.
var errAhead = errors.New("a promise above the registry")

// refusesAll: every step about the authority of h is refused with want, and leaves nothing. With errAhead the steps
// know that authority, and would answer: the ask is for the two that keep a promise, with one above the registry of
// the node. That is the last thing that a step looks at before it stops anything.
func (h *heldNode) refusesAll(n *Node, when string, want error) {
	h.t.Helper()
	answers, steps, held := h.answers(), everyStep, fmt.Sprint(n.takeover.answers.Held(h.hash()))
	if want == errAhead {
		steps = promiseSteps
	}
	for _, step := range steps {
		ask := h.ask(n, step)
		if want == errAhead {
			ask.Closes[0].Promise = h.promiseAt(5, h.auth.RegistryRevision+100)
		}
		r, err := askDoor(h.t.Context(), n.takeover.door, ask)
		if _, ahead := errors.AsType[*participant.RevisionAhead](err); ahead {
			err = fmt.Errorf("%w: %w", errAhead, err)
		}
		if !errors.Is(err, want) || r.Answer != nil {
			h.t.Fatalf("%s, step %d: %v, want %v", when, step, err, want)
		}
	}
	if now := fmt.Sprint(n.takeover.answers.Held(h.hash())); h.answers() != answers || now != held {
		h.t.Fatalf("%s: a refused step did something: %s, and before %s", when, now, held)
	}
}

// Each way to an authority, in each role: what the roles of the node hang on, what its steps had while it was
// held, and what they have now are the same objects. So a stop by the steps is one of the roles.
func TestTheRolesAndTheStepsHaveOneSetOfRights(t *testing.T) {
	ways := map[string]func(*heldNode, *Node) error{
		"its own try": func(h *heldNode, n *Node) error { _, err := n.InstallAuthority(); return err },
		"another":     func(h *heldNode, n *Node) error { return n.repl.Install(h.auth) },
		"twice": func(h *heldNode, n *Node) error {
			return errors.Join(n.repl.Install(h.auth), n.repl.Install(h.auth))
		},
		"after a successor": func(h *heldNode, n *Node) error {
			return errors.Join(n.repl.Install(successorOf(h)), n.repl.Install(h.auth))
		},
	}
	kinds := map[int]fence.Kind{roleA: fence.SequencerGate, roleB: fence.PartnerMemory, roleC: fence.OriginChoice}
	for role, kind := range kinds {
		for name, way := range ways {
			if role == roleA && name == "after a successor" {
				continue // its view is a new one there, which this test has no baseline for
			}
			h, n := inRole(t, role)
			before, err := n.stepsUnder(h.auth, h.hash())
			if err != nil {
				t.Fatal(err)
			}
			h.grants.say(nil)
			if err := n.completeFloor(t.Context(), h.auth); err != nil {
				t.Fatal(err)
			}
			if err := way(h, n); err != nil || !n.repl.Installed() {
				t.Fatalf("role %d, %s: %v", role, name, err)
			}
			roles := n.repl.roles.rights[h.hash()]
			now, err := n.stepsUnder(h.auth, h.hash())
			if err != nil || !slices.Equal(roles, now.Closures[0].Rights) || !slices.Equal(roles, before.Closures[0].Rights) {
				t.Fatalf("role %d, %s: another set of rights: %v", role, name, err)
			}
			if n.takeover.known != h.hash() {
				t.Fatalf("role %d, %s: the steps are not those of the installed authority", role, name)
			}
			h.refusesAll(n, name, errAhead)
			h.stopsItsRole(n, kind)
			if _, err := n.repl.gateRight(h.hash()); (err != nil) != (role == roleA) {
				t.Fatalf("role %d, %s: the gate of A: %v", role, name, err)
			}
		}
	}
}

// stopsItsRole: the right that the role of n hangs on admits until a step stops it, and no more then.
func (h *heldNode) stopsItsRole(n *Node, kind fence.Kind) {
	h.t.Helper()
	right, err := n.repl.roles.rights[h.hash()].of(kind)
	if err != nil {
		h.t.Fatal(err)
	}
	leave, err := right.Admit()
	if err != nil {
		h.t.Fatalf("%s: stopped by its own install: %v", kind, err)
	}
	leave()
	if _, err := askDoor(h.t.Context(), n.takeover.door, h.ask(n, participant.StepGate)); err != nil {
		h.t.Fatal(err)
	}
	if _, err := right.Admit(); err == nil {
		h.t.Fatalf("%s: a step stopped other rights than those of the role", kind)
	}
}

// What an install does at the door, at each point of it: nobody is answered while it runs, and behind it only
// the installed authority is known.
func TestAnAskAtEachPointOfAnInstall(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	points := 0
	shut := func(string) {
		points++
		for _, step := range everyStep {
			if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, step)); !errors.Is(err, participant.ErrInstalling) {
				t.Errorf("point %d, step %d: %v", points, step, err)
			}
		}
	}
	before, rights := n.repl.before, n.repl.roles.cfg.rights
	n.repl.before = func(ctx context.Context, a record.NormalAuthority) (func(bool), error) {
		done, err := before(ctx, a)
		if err != nil {
			return done, err
		}
		shut("the look is over")
		return func(installed bool) {
			shut("it is installed")
			done(installed)
		}, nil
	}
	n.repl.roles.cfg.rights = func(a record.NormalAuthority, hash record.Hash) ([]*fence.Participant, error) {
		shut("the roles take their rights")
		return rights(a, hash)
	}
	n.repl.onInstalled(func() { shut("everybody hears of it") })
	if ok, err := n.InstallAuthority(); !ok || err != nil || points != 4 {
		t.Fatalf("%v, %v, %d points", ok, err, points)
	}
	h.refusesAll(n, "installed", errAhead)
	old := h.auth
	successor := successorOf(h)
	if err := n.repl.Install(successor); err != nil || points != 8 {
		t.Fatal(err, points)
	}
	h.refusesAll(n, "about its predecessor", participant.ErrUnknownPredecessor)
	h.change(func(a *record.NormalAuthority) { *a = successor })
	h.refusesAll(n, "about the successor", errAhead)
	h.change(func(a *record.NormalAuthority) { *a = old })
}

// The third way, an I3 to a node that serves: it brings the successor's steps, over the rights that its roles
// have, and after one that is refused those of before are there.
func TestAnI3BringsItsSteps(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := n.repl.AttachReadiness(NewReadinessGate()); err != nil {
		t.Fatal(err)
	}
	p, err := NewTransitionParticipant(n.repl, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	pred, self := h.auth, n.repl.local
	succ := pred
	succ.RegistryRevision++
	succ.Volumes = slices.Clone(pred.Volumes)
	succ.Volumes[0].Epoch++
	inst := ptInstallation(id(90), succ, pred)
	inst.Expected[2] = self
	send := func() error {
		_, err := p.Send(t.Context(), i3(id(90), self.Node), self, transition.InstallRequest{Installation: &inst})
		return err
	}
	done, err := n.takeover.door.Shut(record.Hash{1})
	if err != nil {
		t.Fatal(err)
	}
	if err := send(); !errors.Is(err, participant.ErrOtherInstall) {
		t.Fatalf("beside another install: %v", err)
	}
	done(false)
	h.refusesAll(n, "a refused I3", errAhead)
	if err := send(); err != nil {
		t.Fatal(err)
	}
	h.refusesAll(n, "about the predecessor", participant.ErrUnknownPredecessor)
	h.change(func(a *record.NormalAuthority) { *a = succ })
	h.refusesAll(n, "about the successor", errAhead)
	steps, err := n.stepsUnder(succ, h.hash())
	if err != nil || !slices.Equal(steps.Closures[0].Rights, n.repl.roles.rights[h.hash()]) {
		t.Fatalf("another set of rights: %v", err)
	}
}

// An install whose steps cannot be made changes nothing: what is installed stays, with its steps. For the
// node's own try that is no hold, so a start fails.
func TestAnInstallWithoutItsSteps(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	good := n.takeover.answers
	disk := newSyncDisk(t)
	other, err := participant.OpenStore(t.Context(), disk, id(1), id(9)) // of another node, so no steps come of it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	alone(t, n)
	n.takeover.answers = other
	if held, err := n.installOrHold(t.Context(), h.auth); held || !errors.Is(err, participant.ErrInvalid) || n.repl.Installed() || n.repl.generation != 0 {
		t.Fatalf("held %v, %v", held, err)
	}
	h.steps(n)
	n.takeover.answers = good
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	n.takeover.answers = other
	generation := n.repl.generation
	if err := n.repl.Install(successorOf(h)); !errors.Is(err, participant.ErrInvalid) || !n.repl.Installed() || n.repl.generation != generation {
		t.Fatalf("a successor: %v", err)
	}
	n.takeover.answers = good
	h.refusesAll(n, "after it", errAhead)
}

// An install that fails behind the look: the held node goes on answering, at C, where nothing was built, and at A,
// where its closure was.
func TestAFailedInstallAndTheStepsOfBefore(t *testing.T) {
	for _, role := range []int{roleC, roleA} {
		h, n := inRole(t, role)
		if err := n.repl.Install(h.auth); !errors.Is(err, promise.ErrIncomplete) || n.repl.Installed() {
			t.Fatalf("over an incomplete floor: %v", err)
		}
		if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
			t.Fatal(err)
		}
		h.grants.say(nil)
		if err := n.completeFloor(t.Context(), h.auth); err != nil {
			t.Fatal(err)
		}
		h.closes(n, 0)
	}
}

// closes asks n for a C2, and finds each right that its launch has there closed, that of A with frontier, and no
// more of it given. It returns the ask and its answer.
func (h *heldNode) closes(n *Node, frontier uint64) (participant.Request, []byte) {
	h.t.Helper()
	ask := h.ask(n, participant.StepRights)
	got, err := askDoor(h.t.Context(), n.takeover.door, ask)
	if err != nil {
		h.t.Fatal(err)
	}
	a, err := participant.DecodeAnswer(got.Answer)
	if err != nil || len(a.Results) != 1 || a.Results[0].Outcome != participant.Done {
		h.t.Fatalf("C2 says %+v, %v", a, err)
	}
	var want []participant.Right
	for _, key := range participant.Rights(h.auth, h.hash(), n.repl.local) {
		r := participant.Right{Kind: key.Kind}
		if key.Kind == fence.SequencerGate {
			r.Frontier = frontier
		}
		want = append(want, r)
	}
	if !slices.Equal(a.Results[0].Rights, want) {
		h.t.Fatalf("closed is %+v, want %+v", a.Results[0].Rights, want)
	}
	for _, r := range n.rights[h.hash()] {
		if _, err := r.Admit(); err == nil {
			h.t.Fatalf("%s is given behind C2", r.Domain().Kind)
		}
	}
	if err := n.promises.Shut(h.auth); !errors.Is(err, promise.ErrClosed) {
		h.t.Fatal("no promise is kept: ", err)
	}
	return ask, got.Answer
}

// A node that served and lost its authority answers about another one that is on its disk now, and that it
// never served.
func TestANodeThatServedAnotherAuthority(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	bad := successorOf(h)
	bad.Volumes = slices.Clone(bad.Volumes)
	bad.Volumes[0].Volume = id(77) // without a floor
	if err := n.repl.Install(bad); !errors.Is(err, promise.ErrIncomplete) || n.repl.Installed() {
		t.Fatal(err)
	}
	h.refusesAll(n, "it lost it", errAhead) // the steps of before are there again
	if err := n.knowClosure(h.auth); err != nil {
		t.Fatal(err)
	}
	h.refusesAll(n, "it is on the disk", errAhead)
	served := h.auth
	h.change(func(a *record.NormalAuthority) { *a = successorOf(h) })
	if err := n.knowClosure(h.auth); err != nil {
		t.Fatal(err)
	}
	ask := h.ask(n, participant.StepGate)
	ask.Key.Attempt = id(95) // the door knows what the attempt of h.ask is over
	if _, err := askDoor(t.Context(), h.steps(n), ask); err != nil {
		t.Fatalf("about one that it never served: %v", err)
	}
	gone := *h // since that answer the status looks the attempt up, which reads h.auth
	gone.auth = served
	gone.refusesAll(n, "it is gone", participant.ErrUnknownPredecessor)
}

// C38 with steps: a transition installs a successor while the node is at its own try. What that one brought
// stays behind the door, whatever the node then finds on its disk.
func TestTheLookAtTheDiskTakesNoStepsOfAnInstall(t *testing.T) {
	h, n := inRole(t, roleC)
	h.grants.say(nil)
	if err := n.completeFloor(t.Context(), h.auth); err != nil {
		t.Fatal(err)
	}
	successor := successorOf(h)
	if err := n.repl.Install(successor); err != nil {
		t.Fatal(err)
	}
	known := n.takeover.known
	if err := n.knowClosure(h.auth); err != nil || n.takeover.known != known {
		t.Fatal(err)
	}
	h.refusesAll(n, "the one on the disk", participant.ErrUnknownPredecessor)
	h.change(func(a *record.NormalAuthority) { *a = successor })
	h.refusesAll(n, "the one that is installed", errAhead)
}

// Rule 4 of the door: beside an authority there are no steps that could not say what the node wrote, or that
// have nothing to stop.
func TestWithoutAWordOfItsOwnANodeHasNoSteps(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	roles := roleConfig(t) // each journal by itself
	h.cfg.Replication.Roles = &roles
	n := h.start()
	if !n.repl.Installed() || n.takeover.known != (record.Hash{}) {
		t.Fatal("not installed, or with steps")
	}
	h.refusesAll(n, "without shared journals", participant.ErrNoSteps)

	h, n = inRole(t, roleC)
	n.grants.(*moodyGrants).say(nil)
	if err := n.completeFloor(t.Context(), h.auth); err != nil {
		t.Fatal(err)
	}
	h.change(func(a *record.NormalAuthority) { a.Admitted = []record.UUID{id(3), id(4), id(5)} })
	h.change(func(a *record.NormalAuthority) { a.Volumes = slices.Clone(h.auth.Volumes) })
	h.change(func(a *record.NormalAuthority) { a.Volumes[0].Replicas = h.auth.Admitted })
	if err := n.repl.Install(h.auth); err != nil {
		t.Fatal(err)
	}
	h.refusesAll(n, "an authority without this node", participant.ErrNoSteps)
}

// Every way to other steps at the same moment, beside asks: whatever comes of it, what is behind the door is of
// the installed authority, and nobody begins to serve under one whose rights a step has stopped.
func TestTheStepsFollowTheAuthority(t *testing.T) {
	served, held := 0, 0
	for round := range 6 {
		h, n := inRole(t, roleC)
		h.grants.say(nil)
		if err := n.completeFloor(t.Context(), h.auth); err != nil {
			t.Fatal(err)
		}
		own, successor := h.hash(), successorOf(h)
		next, err := record.NormalAuthorityHash(successor)
		if err != nil {
			t.Fatal(err)
		}
		was := map[record.Hash]bool{} // written by whoever has the door shut
		rights := n.repl.roles.cfg.rights
		n.repl.roles.cfg.rights = func(a record.NormalAuthority, hash record.Hash) ([]*fence.Participant, error) {
			if err := n.takeover.answers.Held(hash); err != nil {
				t.Errorf("round %d: it begins to serve, and is stopped: %v", round, err)
			}
			was[hash] = true
			return rights(a, hash)
		}
		asks := []participant.Request{h.ask(n, participant.StepGate), h.ask(n, participant.StepPreserve)}
		h.allAtOnce(n, round, successor, asks)
		installed, ok := n.repl.installedHash()
		if !ok {
			held++
			continue
		}
		served++
		if n.takeover.known != installed || !was[installed] {
			t.Fatalf("round %d: the steps are under %x, and %x is installed", round, n.takeover.known[:4], installed[:4])
		}
		var want error // the installed one stops
		if installed == next {
			want = participant.ErrUnknownPredecessor
		}
		// An install whose last try met a step has left its mark, and nobody repeats it here (C39).
		n.takeover.door.GiveUp(next)
		n.takeover.door.GiveUpOwn(own)
		for _, r := range asks {
			if _, err := askDoor(t.Context(), n.takeover.door, r); !errors.Is(err, want) {
				t.Fatalf("round %d: %v, want %v", round, err, want)
			}
		}
	}
	t.Logf("%d with an authority, %d without", served, held)
}

// allAtOnce runs each way to an authority beside the others and, in two rounds of three, beside asks.
func (h *heldNode) allAtOnce(n *Node, round int, successor record.NormalAuthority, asks []participant.Request) {
	bad := successor
	bad.Volumes = slices.Clone(bad.Volumes)
	bad.Volumes[0].Volume = id(77) // without a floor, so it leaves no authority
	begin := make(chan struct{})
	var wg sync.WaitGroup
	run := func(times int, f func()) {
		wg.Go(func() {
			<-begin
			for range times {
				f()
			}
		})
	}
	run(10, func() { _ = n.knowClosure(h.auth) })
	run(10, func() { _ = n.knowClosure(successor); _ = n.knowClosure(h.auth) })
	run(10, func() { _ = n.repl.Install(successor) })
	if round%2 == 0 {
		run(10, func() { _ = n.repl.Install(bad) })
	}
	run(10, func() { _, _ = n.InstallAuthority() })
	if round%3 != 0 {
		for i := range asks {
			run(3, func() { _, _ = askDoor(h.t.Context(), n.takeover.door, asks[i]) })
		}
	}
	close(begin)
	wg.Wait()
}
