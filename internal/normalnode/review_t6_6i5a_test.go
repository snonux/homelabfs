package normalnode

// Review of T6 slice 6i-5a (e47d4a66): one set of rights, and the exchange of the steps at an install. See
// REVIEW-ad5-t6-5.md, part 20.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/storage"
)

func stoppedRight(p *fence.Participant) bool {
	select {
	case <-p.Stopped():
		return true
	default:
		return false
	}
}

// storeOfAnother is the answer store of another node, of which no steps come.
func storeOfAnother(t *testing.T) *participant.Store {
	t.Helper()
	s, err := participant.OpenStore(t.Context(), newSyncDisk(t), id(1), id(9))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// foreignGrants answers for one volume with a grant of another lineage, which quarantines it for good.
type foreignGrants struct {
	*moodyGrants
	volume fsapi.UUID
}

func (g *foreignGrants) GetGrant(ctx context.Context, v fsapi.UUID) (coord.Allocation, error) {
	if v == g.volume {
		return coord.Allocation{Revision: 1}, nil
	}
	return g.moodyGrants.GetGrant(ctx, v)
}

// onVolume is the successor of h over another volume, whose floor is its own.
func onVolume(h *heldNode, v record.UUID) record.NormalAuthority {
	next := successorOf(h)
	next.Volumes = slices.Clone(next.Volumes)
	next.Volumes[0].Volume = v
	return next
}

// A held node lives through each failure of an install that builds no role: for its floor, for its steps, for
// its context, beside another install and for a successor that is no better. It has one set of rights all the
// time, and the step that the real door then runs stops just the ones that a role would be given.
func TestReviewT66i5aOneSetThroughEveryFailure(t *testing.T) {
	h, n := inRole(t, roleC)
	alone(t, n) // its reader has the answer store, which is another one for a while
	set := slices.Clone(n.rights[h.hash()])
	if len(set) == 0 {
		t.Fatal("no rights")
	}
	same := func(when string) {
		t.Helper()
		all, err := n.repl.roles.cfg.rights(h.auth, h.hash())
		if err != nil || !slices.Equal(all, set) || slices.ContainsFunc(set, stoppedRight) {
			t.Fatalf("%s: other rights, or stopped ones: %v", when, err)
		}
	}
	fails := func(when string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) || n.repl.Installed() {
			t.Fatalf("%s: %v", when, err)
		}
		same(when)
	}
	fails("floor", n.repl.Install(h.auth), promise.ErrIncomplete)
	h.grants.say(nil)
	if err := n.completeFloor(t.Context(), h.auth); err != nil {
		t.Fatal(err)
	}
	fails("a successor without a floor", n.repl.Install(onVolume(h, id(77))), promise.ErrIncomplete)
	before := n.repl.before
	ctx, cancel := context.WithCancel(t.Context())
	n.repl.before = func(c context.Context, a record.NormalAuthority) (func(bool), error) {
		defer cancel() // the steps are made, and nothing is touched
		return before(c, a)
	}
	_, err := n.repl.installChanging(ctx, h.auth)
	fails("its context", err, context.Canceled)
	n.repl.before = before
	done, err := n.takeover.door.Shut(record.Hash{1})
	if err != nil {
		t.Fatal(err)
	}
	fails("beside another", n.repl.Install(h.auth), participant.ErrOtherInstall)
	done(false)
	good := n.takeover.answers
	n.takeover.answers = storeOfAnother(t)
	fails("its steps", n.repl.Install(h.auth), participant.ErrInvalid)
	n.takeover.answers = good
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if err := n.repl.roles.takeRights(h.auth, h.hash()); err != nil {
		t.Fatal(err)
	}
	for _, r := range n.repl.roles.rights[h.hash()] {
		if !stoppedRight(r) {
			t.Fatalf("a role would get %s, which the step did not stop", r.Domain())
		}
	}
}

// The next launch has rights of its own. Those under an authority that the launch before answered about are
// stopped before anything could be built on them, in the one set, and no role can be.
func TestReviewT66i5aTheNextLaunchHasStoppedRights(t *testing.T) {
	h, n := inRole(t, roleC)
	if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	h.cfg.Replication.Roles.Journals = NewSharedJournals(newSyncDisk(t), sharedLimits)
	h.grants.say(nil)
	next := h.start()
	if next.repl.Installed() || next.repl.local == n.repl.local {
		t.Fatal("it is installed, or the same launch")
	}
	all, err := next.repl.roles.cfg.rights(h.auth, h.hash())
	if err != nil || len(all) == 0 {
		t.Fatal(err)
	}
	for _, r := range all {
		if !stoppedRight(r) || r.Domain().Launch != next.repl.local {
			t.Fatalf("%s is open", r.Domain())
		}
	}
	if err := next.repl.Install(h.auth); !errors.Is(err, ErrStoppedGates) {
		t.Fatal(err)
	}
}

// The making of the steps stops the rights of an authority that the floor closes for good, before its install has
// succeeded. It never touches those of the one that serves: also not if that one is installed again and the
// install ends behind its steps, nor if the steps cannot be made.
func TestReviewT66i5aTheServingRightsAreNotStoppedByAnotherInstall(t *testing.T) {
	h, n := inRole(t, roleC)
	alone(t, n) // its reader has the answer store, which is another one for a while
	h.grants.say(nil)
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	serving := n.repl.roles.rights[h.hash()]
	serves := func(when string) {
		t.Helper()
		if installed, ok := n.repl.installedHash(); !ok || installed != h.hash() || !permitted(n) {
			t.Fatalf("%s: it serves no more", when)
		}
		for _, r := range serving {
			leave, err := r.Admit()
			if err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			leave()
		}
		h.refusesAll(n, when, participant.ErrServed)
	}
	bad := onVolume(h, id(77))
	n.grants = &foreignGrants{h.grants, id(77)}
	_ = n.completeFloor(t.Context(), bad)
	if err := n.promises.Closed(bad); !errors.Is(err, promise.ErrQuarantined) {
		t.Fatal(err)
	}
	before := n.repl.before
	for name, a := range map[string]record.NormalAuthority{"a quarantined successor": bad, "itself": h.auth} {
		ctx, cancel := context.WithCancel(t.Context())
		n.repl.before = func(c context.Context, a record.NormalAuthority) (func(bool), error) {
			defer cancel()
			return before(c, a)
		}
		if _, err := n.repl.installChanging(ctx, a); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		serves(name)
	}
	n.repl.before = before
	hash, err := record.NormalAuthorityHash(bad)
	if err != nil || len(n.rights[hash]) == 0 || !stoppedRight(n.rights[hash][0]) {
		t.Fatalf("the rights of the quarantined one are open: %v", err)
	}
	good := n.takeover.answers
	n.takeover.answers = storeOfAnother(t)
	if err := n.repl.Install(successorOf(h)); !errors.Is(err, participant.ErrInvalid) {
		t.Fatal(err)
	}
	n.takeover.answers = good
	serves("no steps for the successor")
	// One that goes all the way takes the authority along, as before the slice, but not its rights.
	if err := n.repl.Install(bad); !errors.Is(err, promise.ErrQuarantined) || n.repl.Installed() {
		t.Fatal(err)
	}
	if slices.ContainsFunc(serving, stoppedRight) {
		t.Fatal("its rights are stopped")
	}
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	serves("installed again")
}

// orderless is a carrier with the calls that runs need.
type orderless struct{ carrier }

func (orderless) SendPhase(context.Context, origintxn.Message) error     { return errNoCarrier }
func (orderless) CertificatesAhead(context.Context, record.Launch) error { return errNoCarrier }
func (orderless) TellOrder()                                             {}

// noBaseline is a committed state that cannot be read.
type noBaseline struct{}

func (noBaseline) Baseline(context.Context) (storage.Snapshot, storage.Limits, error) {
	return storage.Snapshot{}, storage.Limits{}, errInjected
}

// B serves from the moment that the transport lets the authority in: if its role cannot be built right behind
// that, the node is held, and answers nothing about it any more. If A's role cannot be built at all, nothing
// was served, and the held node goes on answering.
func TestReviewT66i5aWhenServingBegins(t *testing.T) {
	for _, role := range []int{roleB, roleA} {
		h, n := inRole(t, role)
		h.grants.say(nil)
		if err := n.completeFloor(t.Context(), h.auth); err != nil {
			t.Fatal(err)
		}
		cfg := &n.repl.roles.cfg
		cfg.Committed = noBaseline{}
		if role == roleB {
			cfg.runs, cfg.Carrier = &runsConfig{}, orderless{}
		}
		let := false
		served := n.repl.served
		n.repl.served = func(hash record.Hash) {
			let = permitted(n)
			served(hash)
		}
		if err := n.repl.Install(h.auth); !errors.Is(err, errInjected) || n.repl.Installed() || permitted(n) {
			t.Fatalf("role %d: %v", role, err)
		}
		if role == roleB {
			if !let {
				t.Fatal("B was never let in")
			}
			h.refusesAll(n, "B was let in", participant.ErrServed)
			continue
		}
		if _, err := askDoor(t.Context(), h.steps(n), h.ask(n, participant.StepGate)); err != nil {
			t.Fatalf("A was not built: %v", err)
		}
	}
}

// An install that fails for its steps says so: the error names the cause, the status has it, and nothing is
// called a hold. The next try, with steps, gets in.
func TestReviewT66i5aAnInstallWithoutStepsSaysSo(t *testing.T) {
	h, n := inRole(t, roleC)
	alone(t, n)
	h.grants.say(nil)
	good := n.takeover.answers
	n.takeover.answers = storeOfAnother(t)
	held, err := n.installOrHold(t.Context(), h.auth)
	if held || err == nil || !strings.Contains(err.Error(), "no takeover steps for the authority to install") {
		t.Fatal(held, err)
	}
	if why, ok := n.Held(); !ok || why.Reason != HeldOther || !errors.Is(why.Err, participant.ErrInvalid) {
		t.Fatalf("the status: %+v", why)
	}
	n.takeover.answers = good
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

// Everybody who asks for the rights of an authority at the same moment gets the same ones.
func TestReviewT66i5aOneSetForAllAtOnce(t *testing.T) {
	h, n := inRole(t, roleA)
	for round := range byte(20) {
		a := h.auth
		a.Closure = id(150 + round)
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			t.Fatal(err)
		}
		var sets [12][]*fence.Participant
		var all sync.WaitGroup
		begin := make(chan struct{})
		for i := range sets {
			all.Go(func() {
				<-begin
				switch i % 3 {
				case 0:
					if cfg, err := n.stepsUnder(a, hash); err == nil && len(cfg.Closures) == 1 {
						sets[i] = cfg.Closures[0].Rights
					}
				case 1:
					sets[i], _ = n.rightsUnder(a, hash)
				default:
					if n.repl.roles.takeRights(a, hash) == nil {
						n.repl.roles.mu.Lock()
						sets[i] = n.repl.roles.rights[hash]
						n.repl.roles.mu.Unlock()
					}
				}
			})
		}
		close(begin)
		all.Wait()
		for _, s := range sets {
			if len(s) != 2 || !slices.Equal(s, sets[0]) {
				t.Fatalf("round %d: %d rights, or others", round, len(s))
			}
		}
	}
}
