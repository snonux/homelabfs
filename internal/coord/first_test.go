package coord

import (
	"errors"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

func firstOf(p Policy) First {
	return First{Volume: id(5), History: p.Registry.Volumes[0].History, Authority: hash(0xa1), Lineage: []string{hash(0x0f)},
		Sequencer: Launch{Node: id(2), Incarnation: id(31)}, Partner: Launch{Node: id(3), Incarnation: id(32)}}
}

func register(t *testing.T, f fixture, p Policy, x First) (Observation, error) {
	t.Helper()
	return RegisterFirst(t.Context(), f.operator, f.controller, p, x)
}

// nothing checks that etcd holds nothing of the volume, and with policy false no policy.
func nothing(t *testing.T, f fixture, policy bool) {
	t.Helper()
	if o, err := f.daemon.Observe(t.Context(), id(5)); err != nil || o.Grant != nil || o.Activation != nil {
		t.Fatalf("something is there: %+v, %v", o, err)
	}
	if _, err := f.daemon.GetPolicy(t.Context()); (err == nil) != policy {
		t.Fatalf("policy: %v", err)
	}
}

func testRegisterFirst(t *testing.T, f fixture) {
	ctx, p := t.Context(), policy(f.operator.cluster)
	x := firstOf(p)
	for _, c := range [][2]*Client{{f.controller, f.controller}, {f.operator, f.operator}, {f.daemon, f.daemon}, {f.operator, f.daemon}} {
		if _, err := RegisterFirst(ctx, c[0], c[1], p, x); !errors.Is(err, ErrDenied) {
			t.Fatalf("without the rights: %v", err)
		}
	}
	nothing(t, f, false)
	o, err := register(t, f, p, x)
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.daemon.GetPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g, a := o.Grant.Grant, o.Activation.Activation
	if o.Grant.Revision != o.Activation.Revision || g.History != x.History || g.Owner != id(2) || g.Incarnation != id(31) || g.PolicyRevision != s.Revision ||
		a.Authority != x.Authority || a.Sequencer != x.Sequencer || a.Partner != x.Partner {
		t.Fatalf("%+v %+v", g, a)
	}
	again, err := register(t, f, p, x)
	if err != nil || again.Grant.Revision != o.Grant.Revision {
		t.Fatalf("the same again: %+v, %v", again, err)
	}
	// What it is for: a takeover reserves above it.
	r, err := f.controller.Reserve(ctx, ReserveRequest{Attempt: id(40), Controller: Launch{id(3), id(32)}, Trigger: TriggerSequencer,
		Members: []MemberRevision{{id(5), o.Grant.Revision}}, Predecessors: []string{x.Authority}, PolicyRevision: s.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if h := r.Attempt.Reserved[0].History; h.Epoch != 2 || h.CoordinatorTerm != 2 || h.Configuration == x.History.Configuration {
		t.Fatalf("reserved %+v", h)
	}
	if _, err := register(t, f, p, x); !errors.Is(err, ErrOtherAuthority) {
		t.Fatalf("beside an attempt: %v", err)
	}
}

// Each other thing that etcd can hold is refused, and stays as it is.
func testRegisterFirstRefuses(t *testing.T, f fixture) {
	p := policy(f.operator.cluster)
	x := firstOf(p)
	o, err := register(t, f, p, x)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*First){
		"authority": func(x *First) { x.Authority = hash(0xa2) },
		"lineage":   func(x *First) { x.Lineage = []string{hash(0x0e)} },
		"sequencer": func(x *First) { x.Sequencer.Incarnation = id(33) },
		"partner":   func(x *First) { x.Partner.Incarnation = id(33) },
	} {
		y := x
		change(&y)
		if _, err := register(t, f, p, y); !errors.Is(err, ErrOtherAuthority) {
			t.Errorf("another %s: %v", name, err)
		}
	}
	if now, err := f.daemon.Observe(t.Context(), id(5)); err != nil || now.Grant.Revision != o.Grant.Revision || now.Activation.Revision != o.Activation.Revision {
		t.Fatalf("a refusal wrote: %+v, %v", now, err)
	}
}

// A grant of Allocate alone is no authority, and nothing is put beside it.
func testRegisterFirstBesideAGrant(t *testing.T, f fixture) {
	p := policy(f.operator.cluster)
	s, err := f.operator.PutPolicy(t.Context(), 0, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.controller.Allocate(t.Context(), Request{Volume: id(5), Owner: id(2), Incarnation: id(9), PolicyRevision: s.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, err := register(t, f, p, firstOf(p)); !errors.Is(err, ErrOtherAuthority) {
		t.Fatalf("beside a grant: %v", err)
	}
	if o, err := f.daemon.Observe(t.Context(), id(5)); err != nil || o.Activation != nil {
		t.Fatalf("%+v, %v", o, err)
	}
}

// A stored policy has to hold the volume and the nodes as they are; more volumes may be there.
func testRegisterFirstPolicy(t *testing.T, newFixture factory) {
	for name, c := range map[string]struct {
		change func(*Policy)
		good   bool
	}{
		"one more volume": {func(p *Policy) {
			p.Registry.Volumes = closurePolicy(p.Registry.Cluster).Registry.Volumes
			p.Registry.Nodes = p.Registry.Nodes[:3]
		}, true},
		"another order": {func(p *Policy) {
			slices.Reverse(p.Registry.Nodes)
			slices.Reverse(p.Registry.Volumes[0].Members)
		}, true},
		"registry":      {func(p *Policy) { p.Registry.Revision = 2 }, false},
		"address":       {func(p *Policy) { p.Registry.Nodes[2].Addresses = []netip.Addr{netip.MustParseAddr("192.0.2.9")} }, false},
		"one more node": {func(p *Policy) { p.Registry.Nodes = closurePolicy(p.Registry.Cluster).Registry.Nodes }, false},
		"no volume":     {func(p *Policy) { p.Registry.Volumes = nil }, false},
		"configuration": {func(p *Policy) { p.Registry.Volumes[0].History.Configuration = id(77) }, false},
		"roles": {func(p *Policy) {
			m := p.Registry.Volumes[0].Members
			m[0].Role, m[1].Role = m[1].Role, m[0].Role
		}, false},
		"emergency": {func(p *Policy) { p.Mode, p.EmergencyGeneration, p.ServingNode = Emergency, id(70), id(2) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			stored := policy(f.operator.cluster)
			c.change(&stored)
			if _, err := f.operator.PutPolicy(t.Context(), 0, stored); err != nil {
				t.Fatal(err)
			}
			p := policy(f.operator.cluster)
			_, err := register(t, f, p, firstOf(p))
			if c.good && err != nil || !c.good && !errors.Is(err, ErrOtherPolicy) {
				t.Fatal(err)
			}
			if !c.good {
				nothing(t, f, true)
			}
		})
	}
}

func testRegisterFirstArguments(t *testing.T, f fixture) {
	for name, change := range map[string]func(*Policy, *First){
		"no volume":              func(_ *Policy, x *First) { x.Volume = fsapi.UUID{} },
		"hash":                   func(_ *Policy, x *First) { x.Authority = "a1" },
		"no lineage":             func(_ *Policy, x *First) { x.Lineage = nil },
		"history":                func(_ *Policy, x *First) { x.History.Epoch = 7 },
		"partner no member":      func(_ *Policy, x *First) { x.Partner.Node = id(8) },
		"sequencer no member":    func(_ *Policy, x *First) { x.Sequencer.Node = id(8) },
		"one node":               func(_ *Policy, x *First) { x.Partner.Node = x.Sequencer.Node },
		"policy of a cluster":    func(p *Policy, _ *First) { p.Registry.Cluster = id(9) },
		"sequencer not admitted": func(p *Policy, _ *First) { p.Registry.Nodes[0].Admission = cluster.Pending },
	} {
		p := policy(f.operator.cluster)
		x := firstOf(p)
		change(&p, &x)
		if _, err := register(t, f, p, x); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	nothing(t, f, false)
}

// Two operators with two files: one wins, whatever the order. With one file both succeed.
func testRegisterFirstRace(t *testing.T, f fixture, same bool) {
	p := policy(f.operator.cluster)
	files := []First{firstOf(p), firstOf(p)}
	if !same {
		files[1].Authority = hash(0xa2)
	}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range files {
		wg.Go(func() { _, errs[i] = RegisterFirst(t.Context(), f.operator, f.controller, p, files[i]) })
	}
	wg.Wait()
	if same {
		if errs[0] != nil || errs[1] != nil {
			t.Fatal(errs)
		}
		return
	}
	if errs[0] != nil {
		errs[0], errs[1], files[0], files[1] = errs[1], errs[0], files[1], files[0]
	}
	if errs[0] != nil || !errors.Is(errs[1], ErrOtherAuthority) {
		t.Fatal(errs)
	}
	if o, err := f.daemon.Observe(t.Context(), id(5)); err != nil || o.Activation.Activation.Authority != files[0].Authority {
		t.Fatalf("%+v, %v", o, err)
	}
}

func runFirstContract(t *testing.T, newFixture factory) {
	t.Helper()
	t.Run("First", func(t *testing.T) { testRegisterFirst(t, newFixture(t)) })
	t.Run("FirstRefuses", func(t *testing.T) { testRegisterFirstRefuses(t, newFixture(t)) })
	t.Run("FirstBesideAGrant", func(t *testing.T) { testRegisterFirstBesideAGrant(t, newFixture(t)) })
	t.Run("FirstPolicy", func(t *testing.T) { testRegisterFirstPolicy(t, newFixture) })
	t.Run("FirstArguments", func(t *testing.T) { testRegisterFirstArguments(t, newFixture(t)) })
	t.Run("FirstRaceOneFile", func(t *testing.T) { testRegisterFirstRace(t, newFixture(t), true) })
	t.Run("FirstRaceTwoFiles", func(t *testing.T) { testRegisterFirstRace(t, newFixture(t), false) })
}

// An answer that is lost at either write is found again in the same call; without a quorum at
// any point the call says so, and the same call later ends it.
func TestRegisterFirstLostAnswers(t *testing.T) {
	for _, at := range []string{"policy", "authority", "both"} {
		t.Run(at, func(t *testing.T) {
			_, op, ctl := firstMemory(t)
			if at != "authority" {
				op.LoseNextCommitReply()
			}
			if at != "policy" {
				ctl.LoseNextCommitReply()
			}
			p := policy(id(1))
			if o, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, firstOf(p)); err != nil || o.Activation == nil {
				t.Fatalf("%+v, %v", o, err)
			}
		})
	}
}

func TestRegisterFirstGoesOn(t *testing.T) {
	p := policy(id(1))
	for _, at := range []string{"before the policy", "before the authority"} {
		t.Run(at, func(t *testing.T) {
			m, op, ctl := firstMemory(t)
			cut := func() { m.SetQuorum(false) }
			if at == "before the policy" {
				op.store.(*memoryBackend).beforeCommit = cut
			} else {
				ctl.store.(*memoryBackend).beforeCommit = cut
			}
			if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, firstOf(p)); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("without a quorum: %v", err)
			}
			m.SetQuorum(true)
			op.store.(*memoryBackend).beforeCommit, ctl.store.(*memoryBackend).beforeCommit = nil, nil
			if o, err := ctl.Observe(t.Context(), id(5)); err != nil || o.Grant != nil || o.Activation != nil {
				t.Fatalf("%+v, %v", o, err)
			}
			if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, firstOf(p)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The policy goes on between the two writes: nothing is written under the later one.
func TestRegisterFirstPolicyMovesOn(t *testing.T) {
	_, op, ctl := firstMemory(t)
	p := policy(id(1))
	ctl.store.(*memoryBackend).beforeCommit = func() {
		s, err := op.GetPolicy(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		s.Policy.Registry.Revision++
		if _, err := op.PutPolicy(t.Context(), s.Revision, s.Policy); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, firstOf(p)); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if o, err := ctl.Observe(t.Context(), id(5)); err != nil || o.Grant != nil {
		t.Fatalf("%+v, %v", o, err)
	}
}

// A configuration that another volume took is never given a second history.
func TestRegisterFirstUsedConfiguration(t *testing.T) {
	_, op, ctl := firstMemory(t)
	p := closurePolicy(id(1))
	ctl.newConfiguration = func() (fsapi.UUID, error) { return id(99), nil }
	s, err := op.PutPolicy(t.Context(), 0, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.Allocate(t.Context(), Request{Volume: id(20), Owner: id(2), Incarnation: id(9), PolicyRevision: s.Revision}); err != nil {
		t.Fatal(err)
	}
	p.Registry.Revision, p.Registry.Volumes[0].History.Configuration = 2, id(99)
	if _, err := op.PutPolicy(t.Context(), s.Revision, p); err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterFirst(t.Context(), op.Client, ctl.Client, p, firstOf(p)); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func firstMemory(t *testing.T) (*Memory, *MemoryClient, *MemoryClient) {
	t.Helper()
	m, err := NewMemory(id(1))
	if err != nil {
		t.Fatal(err)
	}
	op, err := m.Connect(Operator)
	if err != nil {
		t.Fatal(err)
	}
	ctl, err := m.Connect(Controller)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = op.Close(); _ = ctl.Close() })
	return m, op, ctl
}
