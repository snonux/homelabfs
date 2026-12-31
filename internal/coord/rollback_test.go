package coord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

func runRollbackContract(t *testing.T, newFixture factory) {
	t.Helper()
	for name, test := range map[string]func(*testing.T, fixture){
		"BeginAndCommit":     testRollback,
		"Check":              testRollbackCheck,
		"HoldRefuses":        testRollbackHoldRefuses,
		"OtherClosure":       testRollbackOtherClosure,
		"Refused":            testRollbackRefused,
		"BesideATakeover":    testRollbackBesideATakeover,
		"SupersedeATakeover": testRollbackSupersedesATakeover,
		"Largest":            testRollbackLargest,
		"Supersede":          testRollbackSupersedes,
		"SupersedeAndCommit": testRollbackSupersedeAndCommit,
		"UsedGeneration":     testRollbackUsedGeneration,
		"Serial":             testRollbackSerial,
		"UnknownAnswers":     testRollbackUnknownAnswers,
		"BehindTheRead":      testRollbackBehindTheRead,
		"Damaged":            testRollbackDamaged,
	} {
		t.Run("Rollback"+name, func(t *testing.T) { test(t, newFixture(t)) })
	}
	t.Run("RollbackEachCompare", func(t *testing.T) { testRollbackEachCompare(t, newFixture) })
	for round := range 3 {
		t.Run(fmt.Sprintf("RollbackRacesReserve%d", round), func(t *testing.T) { testRollbackRacesReserve(t, newFixture(t)) })
	}
}

// faulty is a store with one fault at the next commit.
type faulty struct {
	backend
	before func()      // runs between the reads of a call and its commit
	lost   string      // "request": it never arrives. "answer": it is done and nobody says so
	silent bool        // from then on nothing answers
	checks []condition // of the last commit
}

func withFaults(c *Client) (*Client, *faulty) {
	f := &faulty{backend: c.store}
	d := *c
	d.store = f
	return &d, f
}

func (f *faulty) commit(ctx context.Context, checks []condition, updates []update) (int64, error) {
	f.checks = checks
	if run := f.before; run != nil {
		f.before = nil
		run()
	}
	lost := f.lost
	f.lost = ""
	if lost == "request" {
		return 0, fmt.Errorf("lost: %w", ErrUnavailable)
	}
	revision, err := f.backend.commit(ctx, checks, updates)
	if lost == "answer" {
		return 0, fmt.Errorf("lost: %w", ErrUnavailable)
	}
	return revision, err
}

func (f *faulty) read(ctx context.Context, local bool, keys ...string) ([]value, error) {
	if f.silent && f.checks != nil {
		return nil, fmt.Errorf("silent: %w", ErrUnavailable)
	}
	return f.backend.read(ctx, local, keys...)
}

// at is the revision of the store, which every write moves.
func at(t *testing.T, f fixture) int64 { t.Helper(); return gateLook(t, f.daemon).Revision }

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func wants(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// planned is the request of a good plan over what etcd has now. The generation n has the configuration n+100.
func planned(t *testing.T, f fixture, transition, generation byte, supersedes ...byte) RollbackRequest {
	t.Helper()
	look, s := gateLook(t, f.daemon), must[Snapshot](t)(f.daemon.GetPolicy(t.Context()))
	r := RollbackRequest{Transition: id(transition), Closure: id(90), Volume: id(5), Plan: hash(transition), Sequencer: Launch{id(2), id(131)}, Partner: Launch{id(3), id(132)},
		Predecessors: []string{look.Activation.Activation.Authority}, Registry: s.Policy.Registry.Revision,
		PolicyRevision: s.Revision, GrantRevision: look.Grant.Revision, ActivationRevision: look.Activation.Revision}
	known := []cluster.History{look.Grant.Grant.History}
	for _, v := range s.Policy.Registry.Volumes {
		if v.ID == id(5) {
			known = append(known, v.History)
		}
	}
	if look.Reservation != nil {
		r.ReservationRevision, known = look.Reservation.Revision, append(known, look.Reservation.Reservation.History)
	}
	for _, h := range known {
		r.Ended, r.History.Epoch = append(r.Ended, h.Generation), max(r.History.Epoch, h.Epoch)
	}
	slices.SortFunc(r.Ended, func(a, b fsapi.UUID) int { return slices.Compare(a[:], b[:]) })
	r.Ended = slices.Compact(r.Ended)
	r.History.Generation, r.History.Configuration, r.History.CoordinatorTerm = id(generation), id(generation+100), 1
	r.History.Epoch++
	for _, x := range supersedes {
		r.Supersedes = append(r.Supersedes, id(x))
	}
	return r
}

func commitOf(r Rollback) RollbackCommit {
	lineage := append([]string{hash(0xfe)}, r.Attempt.Predecessors...)
	slices.Sort(lineage)
	return RollbackCommit{Transition: r.Loss.Transition, Authority: hash(0xd0 + r.Loss.Transition[15]&0xf), Lineage: lineage}
}

func begin(t *testing.T, f fixture, transition, generation byte, supersedes ...byte) Rollback {
	t.Helper()
	return must[Rollback](t)(f.both.BeginRollback(t.Context(), planned(t, f, transition, generation, supersedes...)))
}

func state(t *testing.T, f fixture, transition byte, want RollbackState) Rollback {
	t.Helper()
	r := must[Rollback](t)(f.both.GetRollback(t.Context(), id(transition)))
	if r.State != want {
		t.Fatalf("rollback %d is %s, want %s", transition, r.State, want)
	}
	return r
}

// takeover is a whole one of whatever is active.
func takeover(t *testing.T, f fixture, attempt byte, supersedes ...fsapi.UUID) {
	t.Helper()
	r := reserveNow(t, f, attempt, supersedes...)
	must[AttemptRecord](t)(f.controller.Reserve(t.Context(), r))
	must[ActivatedClosure](t)(f.controller.Activate(t.Context(), activateNow(t, f, attempt)))
}

func reserveNow(t *testing.T, f fixture, attempt byte, supersedes ...fsapi.UUID) ReserveRequest {
	t.Helper()
	look, s := gateLook(t, f.daemon), must[Snapshot](t)(f.daemon.GetPolicy(t.Context()))
	return ReserveRequest{Attempt: id(attempt), Controller: Launch{id(3), id(32)}, Trigger: TriggerSequencer, Members: []MemberRevision{{id(5), look.Grant.Revision}},
		Predecessors: []string{look.Activation.Activation.Authority}, Supersedes: supersedes, PolicyRevision: s.Revision}
}

func activateNow(t *testing.T, f fixture, attempt byte) ActivateRequest {
	t.Helper()
	return ActivateRequest{Attempt: id(attempt), Authority: hash(attempt), Manifest: hash(0xb1), Sequencer: Launch{id(3), id(32)}, Partner: Launch{id(4), id(33)},
		Activations: []MemberRevision{{id(5), gateLook(t, f.daemon).Activation.Revision}}}
}

func testRollback(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	if _, err := f.both.GetRollback(ctx, id(41)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before L2: %v", err)
	}
	_, err := f.both.CommitRollback(ctx, RollbackCommit{id(41), hash(0xd9), []string{hash(0xa1)}})
	wants(t, "a commit without L2", err, ErrNotFound)
	req := planned(t, f, 41, 51)
	for _, c := range []*Client{f.daemon, f.controller} {
		_, err := c.BeginRollback(ctx, req)
		wants(t, "L2 without the right", err, ErrDenied)
		_, err = c.CommitRollback(ctx, RollbackCommit{id(41), hash(0xd9), []string{hash(0xa1)}})
		wants(t, "L7 without the right", err, ErrDenied)
	}
	r := must[Rollback](t)(f.both.BeginRollback(ctx, req))

	s := must[Snapshot](t)(f.daemon.GetPolicy(ctx))
	h := s.Policy.LossHold
	if s.Revision != r.Revision || h == nil || h.Closure != id(90) || h.Transition != id(41) || !slices.Equal(h.Members, []fsapi.UUID{id(5)}) ||
		s.Policy.Registry.Volumes[0].History.Generation != id(6) || s.Policy.Registry.Revision != 1 {
		t.Fatalf("the policy behind L2: %+v", s)
	}
	a := must[AttemptRecord](t)(f.daemon.GetAttempt(ctx, id(41)))
	look := gateLook(t, f.daemon)
	if a.Revision != r.Revision || a.Attempt.Trigger != TriggerRollback || a.Attempt.Reserved[0].History != req.History ||
		look.Reservation.Revision != r.Revision || look.Reservation.Reservation.Attempt != id(41) || look.Reservation.Reservation.History != req.History ||
		look.Grant.Revision != req.GrantRevision || look.Activation.Revision != req.ActivationRevision {
		t.Fatalf("%+v, %+v", a, look)
	}
	if r.Loss.Serial != 1 || r.Loss.Plan != req.Plan || r.Committed != nil {
		t.Fatalf("%+v", r.Loss)
	}
	before := at(t, f)
	if again := must[Rollback](t)(f.both.BeginRollback(ctx, req)); again.Revision != r.Revision || again.State != RollbackHeld || at(t, f) != before {
		t.Fatalf("the same again: %+v", again)
	}
	other := req
	other.Plan = hash(0x77)
	_, err = f.both.BeginRollback(ctx, other)
	wants(t, "the same transition with another plan", err, ErrConflict)

	c := commitOf(r)
	bad := c
	bad.Lineage = []string{hash(0xfe)}
	if _, err := f.both.CommitRollback(ctx, bad); err == nil {
		t.Error("a lineage without the predecessor")
	}
	bad = c
	bad.Lineage = []string{c.Authority}
	_, err = f.both.CommitRollback(ctx, bad)
	wants(t, "an authority before itself", err, ErrDenied)
	if at(t, f) != before {
		t.Fatal("a refusal wrote")
	}
	done := must[Rollback](t)(f.both.CommitRollback(ctx, c))
	look, s = gateLook(t, f.daemon), must[Snapshot](t)(f.daemon.GetPolicy(ctx))
	x := look.Activation.Activation
	if done.State != RollbackCommitted || s.Policy.LossHold != nil || s.Policy.Registry.Volumes[0].History != req.History || s.Policy.Registry.Revision != 1 ||
		look.Grant.Revision != s.Revision || look.Activation.Revision != s.Revision || look.Reservation.Revision != r.Revision ||
		look.Grant.Grant.History != req.History || look.Grant.Grant.Owner != id(2) || look.Grant.Grant.Incarnation != id(131) ||
		x.Attempt != id(41) || x.Authority != c.Authority || x.Sequencer != req.Sequencer || x.Partner != req.Partner || !slices.Equal(x.Lineage, c.Lineage) {
		t.Fatalf("behind L7: %+v, %+v, %+v", done, look, s)
	}
	before = at(t, f)
	check := func(when string) {
		t.Helper()
		if again := must[Rollback](t)(f.both.CommitRollback(ctx, c)); again.Committed.Revision != done.Committed.Revision {
			t.Errorf("%s, L7 again: %+v", when, again)
		}
		if again := must[Rollback](t)(f.both.BeginRollback(ctx, req)); again.State != RollbackCommitted {
			t.Errorf("%s, L2 again: %+v", when, again)
		}
		bad := c
		bad.Authority = hash(0x99)
		_, err := f.both.CommitRollback(ctx, bad)
		wants(t, when+", L7 with another authority", err, ErrConflict)
		state(t, f, 41, RollbackCommitted)
	}
	check("behind L7")
	if at(t, f) != before {
		t.Fatal("a repeat wrote")
	}
	takeover(t, f, 42, id(41))
	if g := gateLook(t, f.daemon).Grant.Grant.History; g.Epoch != req.History.Epoch+1 || g.CoordinatorTerm != 2 || g.Generation != id(51) {
		t.Fatalf("the next takeover got %+v", g)
	}
	before = at(t, f)
	check("behind a takeover")
	if at(t, f) != before {
		t.Fatal("a repeat wrote")
	}
}

// The check for the plan says what L2 would say now, and writes nothing.
func testRollbackCheck(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	good := planned(t, f, 41, 51)
	before := at(t, f)
	if err := f.both.CheckRollback(ctx, good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*RollbackRequest){
		"another policy":      func(r *RollbackRequest) { r.PolicyRevision-- },
		"another grant":       func(r *RollbackRequest) { r.GrantRevision-- },
		"another activation":  func(r *RollbackRequest) { r.ActivationRevision-- },
		"a used generation":   func(r *RollbackRequest) { r.History.Generation = r.Ended[0] },
		"no predecessor":      func(r *RollbackRequest) { r.Predecessors = []string{hash(0x55)} },
		"an epoch from below": func(r *RollbackRequest) { r.History.Epoch = 1 },
	} {
		bad := planned(t, f, 41, 51)
		change(&bad)
		if err := f.both.CheckRollback(ctx, bad); err == nil {
			t.Errorf("%s: L2 would refuse it", name)
		}
	}
	if at(t, f) != before {
		t.Fatal("the check wrote")
	}
	must[Rollback](t)(f.both.BeginRollback(ctx, good))
	wants(t, "a transition that etcd has", f.both.CheckRollback(ctx, good), ErrConflict)
	wants(t, "beside a hold", f.both.CheckRollback(ctx, planned(t, f, 42, 52)), ErrLossHold)
	if err := f.both.CheckRollback(ctx, planned(t, f, 42, 52, 41)); err != nil {
		t.Fatal(err)
	}
}

// Whatever a writer read before, the hold refuses him, and nothing is written.
func testRollbackHoldRefuses(t *testing.T, f fixture) {
	ctx := t.Context()
	look, old := registered(t, f)
	r := begin(t, f, 41, 51)
	held := must[Snapshot](t)(f.daemon.GetPolicy(ctx))
	before := at(t, f)
	for _, revision := range []int64{old.Revision, held.Revision} {
		for _, supersedes := range [][]fsapi.UUID{nil, {id(41)}} {
			q := reserveNow(t, f, 43, supersedes...)
			q.PolicyRevision = revision
			_, err := f.controller.Reserve(ctx, q)
			wants(t, "Reserve", err, ErrLossHold)
		}
		_, err := f.controller.Allocate(ctx, Request{Volume: id(5), Owner: id(2), Incarnation: id(9), PolicyRevision: revision, ExpectedGrant: look.Grant.Revision})
		wants(t, "Allocate", err, ErrLossHold)
		next := old.Policy
		next.Registry.Revision = 2
		_, err = f.operator.PutPolicy(ctx, revision, next)
		wants(t, "PutPolicy", err, ErrLossHold)
		next.Mode, next.EmergencyGeneration, next.ServingNode = Emergency, id(12), id(2)
		_, err = f.operator.PutPolicy(ctx, revision, next)
		wants(t, "PutPolicy of an emergency", err, ErrLossHold)
	}
	_, err := f.controller.Activate(ctx, activateNow(t, f, 41))
	wants(t, "Activate of the rollback's own attempt", err, ErrLossHold)
	wants(t, "the hold is a lost race for a takeover", err, ErrConflict)
	_, err = f.both.PutPolicy(ctx, held.Revision, held.Policy)
	wants(t, "a policy that brings a hold", err, ErrDenied)
	_, err = register(t, f, old.Policy, firstOf(old.Policy))
	wants(t, "RegisterFirst", err, ErrOtherAuthority)
	_, err = register(t, f, held.Policy, firstOf(old.Policy))
	wants(t, "RegisterFirst with a hold", err, ErrDenied)
	_, err = covering(held, nil, old.Policy)
	wants(t, "the policy for a first authority", err, ErrLossHold)
	for name, l := range map[string]GateLook{"before L2": look, "behind L2": gateLook(t, f.daemon)} {
		wants(t, "RecordWithdrawal with a look "+name, f.controller.RecordWithdrawal(ctx, l, withdrawn(f, 2)), ErrConflict)
	}
	if at(t, f) != before {
		t.Fatal("a refusal wrote")
	}
	must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(r)))
	_, err = register(t, f, old.Policy, firstOf(old.Policy))
	wants(t, "RegisterFirst behind L7", err, ErrOtherAuthority)
	_, err = f.controller.Activate(ctx, activateNow(t, f, 41))
	wants(t, "Activate behind L7", err, ErrConflict)
}

// A volume of another closure goes on, but the policy stands still, and a second rollback has to wait.
func testRollbackOtherClosure(t *testing.T, f fixture) {
	ctx := t.Context()
	p := closurePolicy(f.operator.cluster)
	must[Observation](t)(register(t, f, p, firstOf(p)))
	old := must[Snapshot](t)(f.daemon.GetPolicy(ctx))
	early := must[AttemptRecord](t)(f.controller.Reserve(ctx, reserveRequest(60, old.Revision, id(20))))
	begin(t, f, 41, 51)
	_, err := f.controller.Activate(ctx, activateRequest(early))
	if wants(t, "an attempt from before L2", err, ErrConflict); errors.Is(err, ErrLossHold) {
		t.Errorf("the hold is not its own: %v", err)
	}
	held := must[Snapshot](t)(f.daemon.GetPolicy(ctx))
	q := reserveRequest(61, held.Revision, id(20))
	q.Supersedes = []fsapi.UUID{id(60)}
	must[ActivatedClosure](t)(f.controller.Activate(ctx, activateRequest(must[AttemptRecord](t)(f.controller.Reserve(ctx, q)))))
	whole := reserveRequest(62, held.Revision, closureVolumes...)
	_, err = f.controller.Reserve(ctx, whole)
	wants(t, "a closure with the volume in it", err, ErrLossHold)
	held.Policy.LossHold = nil
	held.Policy.Registry.Revision++
	_, err = f.operator.PutPolicy(ctx, held.Revision, held.Policy)
	wants(t, "a policy for the other volume", err, ErrLossHold)
	o := must[Observation](t)(f.daemon.Observe(ctx, id(20)))
	second := planned(t, f, 44, 54)
	second.Volume, second.Closure, second.Predecessors, second.Ended = id(20), id(91), []string{o.Activation.Activation.Authority}, []fsapi.UUID{id(21)}
	second.GrantRevision, second.ActivationRevision = o.Grant.Revision, o.Activation.Revision
	_, err = f.both.BeginRollback(ctx, second)
	wants(t, "a second rollback", err, ErrLossHold)
	second.Supersedes = []fsapi.UUID{id(41)}
	_, err = f.both.BeginRollback(ctx, second)
	wants(t, "a second rollback that names the first", err, ErrLossHold)
}

func testRollbackRefused(t *testing.T, f fixture) {
	registered(t, f)
	good, before := planned(t, f, 41, 51), at(t, f)
	some := errors.New("some error")
	for name, c := range map[string]struct {
		change func(*RollbackRequest)
		want   error
	}{
		"policy revision":         {func(r *RollbackRequest) { r.PolicyRevision++ }, ErrConflict},
		"grant revision":          {func(r *RollbackRequest) { r.GrantRevision++ }, ErrConflict},
		"activation revision":     {func(r *RollbackRequest) { r.ActivationRevision++ }, ErrConflict},
		"reservation revision":    {func(r *RollbackRequest) { r.ReservationRevision++ }, ErrConflict},
		"no grant":                {func(r *RollbackRequest) { r.GrantRevision = 0 }, some},
		"another predecessor":     {func(r *RollbackRequest) { r.Predecessors = []string{hash(0xa2)} }, ErrConflict},
		"another volume":          {func(r *RollbackRequest) { r.Volume = id(77) }, ErrConflict},
		"epoch":                   {func(r *RollbackRequest) { r.History.Epoch-- }, some},
		"term":                    {func(r *RollbackRequest) { r.History.CoordinatorTerm = 2 }, some},
		"generation of now":       {func(r *RollbackRequest) { r.History.Generation = id(6) }, ErrGenerationUsed},
		"the same, not told":      {func(r *RollbackRequest) { r.History.Generation, r.Ended = id(6), []fsapi.UUID{id(8)} }, ErrGenerationUsed},
		"a generation not ended":  {func(r *RollbackRequest) { r.Ended = []fsapi.UUID{id(8)} }, some},
		"configuration of now":    {func(r *RollbackRequest) { r.History.Configuration = id(7) }, ErrGenerationUsed},
		"registry revision":       {func(r *RollbackRequest) { r.Registry = 2 }, ErrOtherPolicy},
		"a partner of elsewhere":  {func(r *RollbackRequest) { r.Partner.Node = id(77) }, ErrDenied},
		"A of elsewhere":          {func(r *RollbackRequest) { r.Sequencer.Node = id(77) }, ErrDenied},
		"one node twice":          {func(r *RollbackRequest) { r.Partner.Node = r.Sequencer.Node }, some},
		"itself superseded":       {func(r *RollbackRequest) { r.Supersedes = []fsapi.UUID{r.Transition} }, some},
		"no plan":                 {func(r *RollbackRequest) { r.Plan = "" }, some},
		"no closure":              {func(r *RollbackRequest) { r.Closure = fsapi.UUID{} }, some},
		"no transition":           {func(r *RollbackRequest) { r.Transition = fsapi.UUID{} }, some},
		"generations in disorder": {func(r *RollbackRequest) { r.Ended = []fsapi.UUID{id(8), id(6)} }, some},
	} {
		r := good
		c.change(&r)
		if _, err := f.both.BeginRollback(t.Context(), r); err == nil || c.want != some && !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if at(t, f) != before {
		t.Fatal("a refusal wrote")
	}
	must[Rollback](t)(f.both.BeginRollback(t.Context(), good))
}

// A takeover that runs keeps the volume, whether the plan saw it or not, and also if the plan names it. One that has ended does not.
func testRollbackBesideATakeover(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	unseen := planned(t, f, 41, 51)
	must[AttemptRecord](t)(f.controller.Reserve(ctx, reserveNow(t, f, 40)))
	_, err := f.both.BeginRollback(ctx, unseen)
	wants(t, "a takeover that the plan did not see", err, ErrConflict)
	_, err = f.both.BeginRollback(ctx, planned(t, f, 41, 51))
	wants(t, "a takeover that the plan saw", err, ErrRediscover)
	must[ActivatedClosure](t)(f.controller.Activate(ctx, activateNow(t, f, 40)))
	_, err = f.both.BeginRollback(ctx, unseen)
	wants(t, "a takeover that ended since", err, ErrConflict)
	req := planned(t, f, 41, 51)
	forgot := req
	forgot.ReservationRevision = 0
	_, err = f.both.BeginRollback(ctx, forgot)
	wants(t, "a reservation that the plan did not see", err, ErrConflict)
	r := must[Rollback](t)(f.both.BeginRollback(ctx, req))
	_, err = f.controller.Activate(ctx, activateNow(t, f, 40))
	wants(t, "that takeover again", err, ErrLossHold)
	must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(r)))
	if g := gateLook(t, f.daemon).Grant.Grant.History; g.Epoch != 3 || g.Generation != id(51) {
		t.Fatalf("%+v", g)
	}
}

// A takeover has reserved and not ended. A plan that names it takes the reservation, and the takeover can never activate.
func testRollbackSupersedesATakeover(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	must[AttemptRecord](t)(f.controller.Reserve(ctx, reserveNow(t, f, 40)))
	req, key := planned(t, f, 41, 51, 40), f.both.attemptKey(id(40))
	before := at(t, f)
	low := req
	low.History.Epoch--
	if _, err := f.both.BeginRollback(ctx, low); err == nil || errors.Is(err, ErrConflict) {
		t.Errorf("the epoch of the takeover: %v", err)
	}
	other := planned(t, f, 41, 51, 39)
	_, err := f.both.BeginRollback(ctx, other)
	wants(t, "another name", err, ErrRediscover)
	if at(t, f) != before {
		t.Fatal("a refusal wrote")
	}
	good := must[value](t)(f.both.store.get(ctx, key))
	put := func(data []byte) { t.Helper(); must[int64](t)(f.both.store.commit(ctx, nil, []update{{key, data}})) }
	for name, data := range map[string][]byte{"damaged": []byte("{}"), "of two volumes": func() []byte {
		a := must[AttemptRecord](t)(f.both.GetAttempt(ctx, id(40))).Attempt
		a.Members, a.Reserved = append(a.Members, id(7)), append(a.Reserved, a.Reserved[0])
		a.Reserved[1].Volume = id(7)
		return must[[]byte](t)(encodeBounded(a, maxAttemptBytes))
	}()} {
		put(data)
		if _, err := f.both.BeginRollback(ctx, req); err == nil {
			t.Fatalf("an attempt %s was superseded", name)
		}
		put(good.bytes)
	}
	c, faults := withFaults(f.both)
	faults.before = func() { put(good.bytes) }
	_, err = c.BeginRollback(ctx, req)
	wants(t, "the attempt was written since", err, ErrConflict)

	r := must[Rollback](t)(f.both.BeginRollback(ctx, req))
	if x := gateLook(t, f.daemon).Reservation; x.Reservation.Attempt != id(41) || x.Reservation.History.Epoch != 3 || !slices.Equal(r.Attempt.Supersedes, []fsapi.UUID{id(40)}) {
		t.Fatalf("%+v", x)
	}
	_, err = f.controller.Activate(ctx, activateNow(t, f, 40))
	wants(t, "the takeover behind L2", err, ErrLossHold)
	r = begin(t, f, 42, 52, 40, 41) // it names all that the first one did
	must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(r)))
	_, err = f.controller.Activate(ctx, activateNow(t, f, 40))
	wants(t, "the takeover behind L7", err, ErrConflict)
	if a := gateLook(t, f.daemon).Activation.Activation; a.Attempt != id(42) {
		t.Fatalf("%+v", a)
	}
	takeover(t, f, 61, id(42))
}

// The takeover activates between the reads of L2 and its commit, or its record is lost.
func TestRollbackSupersedesATakeoverThatIsNoneAnyMore(t *testing.T) {
	f, _ := rvMemory(t)
	registered(t, f)
	must[AttemptRecord](t)(f.controller.Reserve(t.Context(), reserveNow(t, f, 40)))
	req := planned(t, f, 41, 51, 40)
	c, faults := withFaults(f.both)
	faults.before = func() {
		must[ActivatedClosure](t)(f.controller.Activate(t.Context(), activateNow(t, f, 40)))
	}
	_, err := c.BeginRollback(t.Context(), req)
	wants(t, "it activated first", err, ErrConflict)
	if a := gateLook(t, f.daemon); a.Activation.Activation.Attempt != id(40) || a.Reservation.Reservation.Attempt != id(40) {
		t.Fatalf("%+v", a)
	}

	f, m := rvMemory(t)
	registered(t, f)
	must[AttemptRecord](t)(f.controller.Reserve(t.Context(), reserveNow(t, f, 40)))
	m.mu.Lock()
	delete(m.values, f.both.attemptKey(id(40)))
	m.mu.Unlock()
	if _, err := f.both.BeginRollback(t.Context(), planned(t, f, 41, 51, 40)); err == nil {
		t.Error("the reservation of an attempt without a record was taken")
	}
}

// The largest rollback is within what etcd takes in one transaction, and one more of anything is refused before anything is written.
func testRollbackLargest(t *testing.T, f fixture) {
	registered(t, f)
	q := planned(t, f, 41, 51)
	for i := byte(0); len(q.Ended) < MaxEndedGenerations; i++ {
		q.Ended = append(q.Ended, id(150+i))
	}
	for i := byte(0); len(q.Supersedes) < MaxClosureMembers; i++ {
		q.Supersedes = append(q.Supersedes, id(200+i))
	}
	for i := byte(0); len(q.Predecessors) < maxRolledBack; i++ {
		if h := hash(0x10 + i); !slices.Contains(q.Predecessors, h) {
			q.Predecessors = append(q.Predecessors, h)
		}
	}
	slices.Sort(q.Predecessors)
	before := at(t, f)
	for name, more := range map[string]func(*RollbackRequest){
		"generation": func(q *RollbackRequest) { q.Ended = append(slices.Clone(q.Ended), id(199)) },
		"rollback":   func(q *RollbackRequest) { q.Supersedes = append(slices.Clone(q.Supersedes), id(240)) },
		"predecessor": func(q *RollbackRequest) {
			q.Predecessors = append(slices.Clone(q.Predecessors), strings.Repeat("f", 64))
		},
	} {
		x := q
		more(&x)
		if _, err := f.both.BeginRollback(t.Context(), x); err == nil || at(t, f) != before {
			t.Fatalf("one %s more: %v", name, err)
		}
	}
	r := must[Rollback](t)(f.both.BeginRollback(t.Context(), q))
	must[Rollback](t)(f.both.CommitRollback(t.Context(), commitOf(r)))
}

func testRollbackSupersedes(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	first := planned(t, f, 41, 51)
	r1 := must[Rollback](t)(f.both.BeginRollback(ctx, first))
	before := at(t, f)
	_, err := f.both.BeginRollback(ctx, planned(t, f, 42, 52))
	wants(t, "one that does not name it", err, ErrLossHold)
	_, err = f.both.BeginRollback(ctx, planned(t, f, 42, 51, 41))
	wants(t, "the generation of the superseded one", err, ErrGenerationUsed)
	silent := planned(t, f, 42, 51, 41)
	silent.Ended = []fsapi.UUID{id(6)}
	_, err = f.both.BeginRollback(ctx, silent)
	wants(t, "the same, and the plan does not say so", err, ErrGenerationUsed)
	elsewhere := planned(t, f, 42, 52, 41)
	elsewhere.Closure = id(91)
	_, err = f.both.BeginRollback(ctx, elsewhere)
	wants(t, "one of another closure", err, ErrLossHold)
	if at(t, f) != before {
		t.Fatal("a refusal wrote")
	}
	r2 := begin(t, f, 42, 52, 41)
	if look := gateLook(t, f.daemon); r2.Loss.Serial != 2 || look.Reservation.Reservation.Attempt != id(42) || r2.Attempt.Reserved[0].History.Epoch != 3 {
		t.Fatalf("%+v, %+v", r2, look.Reservation)
	}
	state(t, f, 41, RollbackSuperseded)
	state(t, f, 42, RollbackHeld)
	before = at(t, f)
	_, err = f.both.CommitRollback(ctx, commitOf(r1))
	wants(t, "L7 of the superseded one", err, ErrRollbackSuperseded)
	_, err = f.both.BeginRollback(ctx, first)
	wants(t, "L2 of the superseded one", err, ErrRollbackSuperseded)
	_, err = f.both.BeginRollback(ctx, planned(t, f, 43, 53, 41))
	wants(t, "one that names only the first", err, ErrLossHold)
	if at(t, f) != before {
		t.Fatal("a refusal wrote")
	}
	r3 := begin(t, f, 43, 53, 41, 42)
	must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(r3)))
	state(t, f, 41, RollbackSuperseded)
	state(t, f, 42, RollbackSuperseded)
	_, err = f.both.CommitRollback(ctx, commitOf(r2))
	wants(t, "L7 of the second behind that of the third", err, ErrRollbackSuperseded)
	for _, g := range []byte{6, 51, 52, 53} {
		if _, err := f.both.store.get(ctx, f.both.generationKey(id(g))); err != nil {
			t.Errorf("generation %d: %v", g, err)
		}
	}
}

// L7 of a rollback against L2 of the one that supersedes it: whoever is first wins, and the other one is told.
func testRollbackSupersedeAndCommit(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	r1 := begin(t, f, 41, 51)
	late, faults := withFaults(f.both)
	next := planned(t, f, 42, 52, 41)
	faults.before = func() { must[Rollback](t)(f.both.BeginRollback(ctx, next)) }
	_, err := late.CommitRollback(ctx, commitOf(r1))
	wants(t, "L7 behind the L2 of the next", err, ErrRollbackSuperseded)
	if h := gateLook(t, f.daemon).Grant.Grant.History; h.Generation != id(6) {
		t.Fatalf("the superseded one was activated: %+v", h)
	}
	faults.before = func() { must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(state(t, f, 42, RollbackHeld)))) }
	_, err = late.BeginRollback(ctx, planned(t, f, 43, 53, 42))
	wants(t, "L2 behind the L7 of the one that it names", err, ErrConflict)
	state(t, f, 42, RollbackCommitted)
	// A volume that has formed is rolled back once more on purpose, and may name what the marks on old disks name.
	r := begin(t, f, 43, 53, 41, 42)
	must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(r)))
	state(t, f, 42, RollbackCommitted)
}

func testRollbackUsedGeneration(t *testing.T, f fixture) {
	registered(t, f)
	must[Rollback](t)(f.both.CommitRollback(t.Context(), commitOf(begin(t, f, 41, 51))))
	// The policy and the grant have forgotten generation 6, and etcd still knows it.
	back := planned(t, f, 42, 6)
	if slices.Contains(back.Ended, id(6)) {
		t.Fatal("this would show nothing")
	}
	_, err := f.both.BeginRollback(t.Context(), back)
	wants(t, "the first generation", err, ErrGenerationUsed)
	told := planned(t, f, 42, 52)
	told.Ended = append(told.Ended, id(60)) // one that only a statement knows
	must[Rollback](t)(f.both.CommitRollback(t.Context(), commitOf(must[Rollback](t)(f.both.BeginRollback(t.Context(), told)))))
	_, err = f.both.BeginRollback(t.Context(), planned(t, f, 43, 60))
	wants(t, "a generation of a statement", err, ErrGenerationUsed)
}

func testRollbackSerial(t *testing.T, f fixture) {
	registered(t, f)
	req := planned(t, f, 41, 51)
	req.Serial = math.MaxUint64
	if _, err := f.both.BeginRollback(t.Context(), req); err == nil {
		t.Fatal("the serial began again at 0")
	}
	req.Serial = 7 // the disks know more than etcd
	if r := must[Rollback](t)(f.both.BeginRollback(t.Context(), req)); r.Loss.Serial != 8 {
		t.Fatalf("serial %d", r.Loss.Serial)
	}
	req = planned(t, f, 42, 52, 41)
	req.Serial = 3
	if r := must[Rollback](t)(f.both.BeginRollback(t.Context(), req)); r.Loss.Serial != 9 {
		t.Fatalf("serial %d", r.Loss.Serial)
	}
}

func testRollbackUnknownAnswers(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	c, faults := withFaults(f.both)
	req := planned(t, f, 41, 51)
	var com RollbackCommit
	steps := []func() (Rollback, error){
		func() (Rollback, error) { return c.BeginRollback(ctx, req) },
		func() (Rollback, error) { return c.CommitRollback(ctx, com) },
	}
	for i, call := range steps {
		before := at(t, f)
		faults.lost = "request"
		_, err := call()
		wants(t, fmt.Sprintf("step %d, the request is lost", i), err, ErrUnavailable)
		if at(t, f) != before {
			t.Fatal("a lost request wrote")
		}
		faults.lost, faults.silent = "answer", true
		faults.checks = nil
		_, err = call()
		wants(t, fmt.Sprintf("step %d, nothing answers any more", i), err, ErrUnavailable)
		faults.silent = false
		wrote := at(t, f)
		if wrote == before {
			t.Fatal("this shows nothing")
		}
		r := must[Rollback](t)(call())
		if at(t, f) != wrote || r.State != []RollbackState{RollbackHeld, RollbackCommitted}[i] {
			t.Fatalf("step %d again: %+v", i, r)
		}
		com = commitOf(r)
	}
	// With a store that answers again at once, the call itself finds what it wrote.
	req = planned(t, f, 42, 52)
	for i, call := range steps {
		faults.lost = "answer"
		r := must[Rollback](t)(call())
		if r.State != []RollbackState{RollbackHeld, RollbackCommitted}[i] || r.Loss.Transition != id(42) {
			t.Fatalf("step %d: %+v", i, r)
		}
		com = commitOf(r)
	}
}

// Each writer against L2 between what he read and his write, in both orders.
func testRollbackBehindTheRead(t *testing.T, f fixture) {
	ctx := t.Context()
	_, s := registered(t, f)
	next := s.Policy
	next.Registry.Revision = 2
	both, faults := withFaults(f.both)

	req := planned(t, f, 41, 51)
	faults.before = func() { s = must[Snapshot](t)(f.operator.PutPolicy(ctx, s.Revision, next)) }
	_, err := both.BeginRollback(ctx, req)
	wants(t, "L2 behind a PutPolicy", err, ErrConflict)
	_, err = f.both.GetRollback(ctx, id(41))
	wants(t, "nothing of it", err, ErrNotFound)

	req = planned(t, f, 41, 51)
	faults.before = func() { must[AttemptRecord](t)(f.controller.Reserve(ctx, reserveNow(t, f, 40))) }
	_, err = both.BeginRollback(ctx, req)
	wants(t, "L2 behind a Reserve", err, ErrConflict)
	must[ActivatedClosure](t)(f.controller.Activate(ctx, activateNow(t, f, 40)))

	req = planned(t, f, 41, 51)
	faults.before = func() { takeover(t, f, 44, id(40)) }
	_, err = both.BeginRollback(ctx, req)
	wants(t, "L2 behind a whole takeover", err, ErrConflict)

	op, opFaults := withFaults(f.operator)
	opFaults.before = func() { begin(t, f, 41, 51) }
	next.Registry.Revision = 3
	_, err = op.PutPolicy(ctx, s.Revision, next)
	wants(t, "a PutPolicy behind L2", err, ErrConflict)
	must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(state(t, f, 41, RollbackHeld))))

	ctl, ctlFaults := withFaults(f.controller)
	q := reserveNow(t, f, 45, id(41))
	ctlFaults.before = func() { begin(t, f, 42, 52) }
	_, err = ctl.Reserve(ctx, q)
	wants(t, "a Reserve behind L2", err, ErrConflict)
	if look := gateLook(t, f.daemon); look.Reservation.Reservation.Attempt != id(42) {
		t.Fatalf("%+v", look.Reservation)
	}
	state(t, f, 42, RollbackHeld)
}

// L2 and L7 compare every key that they depend on: each one that somebody writes between the read and the commit stops it.
func testRollbackEachCompare(t *testing.T, newFixture factory) {
	for _, step := range []string{"L2", "L7"} {
		number := 1
		for i := 0; i < number; i++ {
			f := newFixture(t)
			ctx := t.Context()
			registered(t, f)
			takeover(t, f, 40)
			c, faults := withFaults(f.both)
			call := func() (Rollback, error) { return c.BeginRollback(ctx, planned(t, f, 42, 52, 41)) }
			begin(t, f, 41, 51)
			if step == "L7" {
				com := commitOf(begin(t, f, 42, 52, 41))
				call = func() (Rollback, error) { return c.CommitRollback(ctx, com) }
			}
			key := ""
			faults.before = func() {
				number, key = len(faults.checks), strings.TrimPrefix(faults.checks[i].key, c.prefix)
				data := []byte("{}")
				if v, err := c.store.(*faulty).get(ctx, faults.checks[i].key); err == nil {
					data = v.bytes
				}
				must[int64](t)(f.both.store.commit(ctx, nil, []update{{faults.checks[i].key, data}}))
			}
			if r, err := call(); err == nil {
				t.Errorf("%s did not compare %s: %+v", step, key, r)
			}
			if look := gateLook(t, f.daemon); step == "L2" && look.Reservation.Reservation.Attempt != id(41) || look.Activation.Activation.Attempt != id(40) {
				t.Errorf("%s wrote beside a write of %s: %+v", step, key, look)
			}
		}
		if want := map[string]int{"L2": 13, "L7": 7}[step]; number != want {
			t.Errorf("%s compares %d keys, want %d", step, number, want)
		}
	}
}

func testRollbackRacesReserve(t *testing.T, f fixture) {
	registered(t, f)
	req, q := planned(t, f, 41, 51), reserveNow(t, f, 40)
	var wg sync.WaitGroup
	var rolled, reserved error
	start := make(chan struct{})
	wg.Go(func() { <-start; _, rolled = f.both.BeginRollback(t.Context(), req) })
	wg.Go(func() { <-start; _, reserved = f.controller.Reserve(t.Context(), q) })
	close(start)
	wg.Wait()
	if (rolled == nil) == (reserved == nil) {
		t.Fatalf("L2: %v, Reserve: %v", rolled, reserved)
	}
	if err := errors.Join(rolled, reserved); !errors.Is(err, ErrConflict) && !errors.Is(err, ErrRediscover) {
		t.Fatal(err)
	}
}

// What this package did not write is an error everywhere, and never "nothing there".
func testRollbackDamaged(t *testing.T, f fixture) {
	ctx := t.Context()
	registered(t, f)
	r := begin(t, f, 41, 51)
	good := map[string]value{}
	for _, key := range []string{f.both.lossKey(id(41)), f.both.attemptKey(id(41)), f.both.prefix + "policy"} {
		good[key] = must[value](t)(f.both.store.get(ctx, key))
	}
	raw := func(u ...update) { t.Helper(); must[int64](t)(f.both.store.commit(ctx, nil, u)) }
	restore := func() {
		var all []update
		for key, v := range good {
			all = append(all, update{key, v.bytes})
		}
		raw(all...)
	}
	for name, u := range map[string]update{
		"another field": {f.both.lossKey(id(41)), []byte(strings.Replace(string(good[f.both.lossKey(id(41))].bytes), "{", `{"More":1,`, 1))},
		"format":        {f.both.lossKey(id(41)), []byte(strings.Replace(string(good[f.both.lossKey(id(41))].bytes), `"Format":1`, `"Format":2`, 1))},
		"too large":     {f.both.lossKey(id(41)), make([]byte, maxClosureKeyBytes+1)},
		"another write": {f.both.attemptKey(id(41)), good[f.both.attemptKey(id(41))].bytes},
		"another hold":  {f.both.prefix + "policy", good[f.both.prefix+"policy"].bytes},
		"a commit":      {f.both.committedKey(id(41)), []byte("{}")},
	} {
		raw(u)
		if x, err := f.both.GetRollback(ctx, id(41)); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %+v, %v", name, x, err)
		}
		if _, err := f.both.CommitRollback(ctx, commitOf(r)); err == nil {
			t.Errorf("%s: committed", name)
		}
		restore()
	}
	if _, err := f.both.GetRollback(ctx, id(40)); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	raw(update{f.both.attemptKey(id(40)), good[f.both.attemptKey(id(41))].bytes})
	if _, err := f.both.GetRollback(ctx, id(40)); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("an attempt without a loss: %v", err)
	}
}

// testRollbackRestored: etcd goes back to before the L2 of the first rollback. restore does that.
func testRollbackRestored(t *testing.T, f fixture, save func() (restore func())) {
	ctx := t.Context()
	registered(t, f)
	restore := save()
	r1 := begin(t, f, 41, 51)
	knew := planned(t, f, 42, 52, 41)
	restore()
	_, err := f.both.CommitRollback(ctx, commitOf(r1))
	wants(t, "L7 of a rollback that etcd forgot", err, ErrNotFound)
	_, err = f.both.BeginRollback(ctx, knew)
	wants(t, "a plan from before the restore", err, ErrConflict)
	req := planned(t, f, 42, 52, 41)
	req.Serial, req.History.Epoch, req.Ended = 1, 3, []fsapi.UUID{id(6), id(51)} // as the statements say
	reused := req
	reused.History.Generation = id(51)
	_, err = f.both.BeginRollback(ctx, reused)
	wants(t, "a generation that the statements know", err, ErrGenerationUsed)

	// The absence is compared: should the first one come to this etcd after all, the second one loses.
	late, faults := withFaults(f.both)
	faults.before = func() { begin(t, f, 41, 51) }
	_, err = late.BeginRollback(ctx, req)
	wants(t, "the first one came between", err, ErrConflict)
	restore()

	r := must[Rollback](t)(f.both.BeginRollback(ctx, req))
	if r.Loss.Serial != 2 {
		t.Fatalf("serial %d", r.Loss.Serial)
	}
	if again := must[Rollback](t)(f.both.BeginRollback(ctx, req)); again.Revision != r.Revision {
		t.Fatalf("the same again: %+v", again)
	}
	must[Rollback](t)(f.both.CommitRollback(ctx, commitOf(r)))
	_, err = f.both.GetRollback(ctx, id(41))
	wants(t, "the first one", err, ErrNotFound)
	_, err = f.both.BeginRollback(ctx, planned(t, f, 43, 51))
	wants(t, "its generation", err, ErrGenerationUsed)
}

func TestMemoryRollbackRestored(t *testing.T) {
	m, op, ctl := firstMemory(t)
	d := must[*MemoryClient](t)(m.Connect(Daemon))
	testRollbackRestored(t, fixture{operator: op.Client, controller: ctl.Client, daemon: d.Client, both: op.Client}, func() func() {
		old := m.SaveRevision()
		return func() {
			if err := m.RestoreRevision(old); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// A policy without a hold keeps its bytes, and a build from before the field refuses one with it.
func TestLossHoldInThePolicy(t *testing.T) {
	p := policy(id(1))
	if raw := must[[]byte](t)(encode(p)); strings.Contains(string(raw), "LossHold") {
		t.Fatalf("%s", raw)
	}
	type before struct {
		Format              uint64
		Registry            cluster.Config
		Mode                Mode
		EmergencyGeneration fsapi.UUID
		ServingNode         fsapi.UUID
		Recovery            []RecoveryPeer
	}
	var old before
	if err := decode(must[[]byte](t)(encode(p)), &old); err != nil {
		t.Fatal(err)
	}
	p.LossHold = &LossHold{Closure: id(90), Transition: id(41), Members: []fsapi.UUID{id(5)}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := decode(must[[]byte](t)(encode(p)), &old); err == nil {
		t.Fatal("a build from before takes a policy with a hold")
	}
	for name, change := range map[string]func(*Policy, *LossHold){
		"closure":    func(_ *Policy, h *LossHold) { h.Closure = fsapi.UUID{} },
		"transition": func(_ *Policy, h *LossHold) { h.Transition = fsapi.UUID{} },
		"no member":  func(_ *Policy, h *LossHold) { h.Members = nil },
		"unknown":    func(_ *Policy, h *LossHold) { h.Members = []fsapi.UUID{id(77)} },
		"emergency":  func(p *Policy, _ *LossHold) { p.Mode, p.EmergencyGeneration, p.ServingNode = Emergency, id(12), id(2) },
	} {
		q, h := p, *p.LossHold
		q.LossHold = &h
		change(&q, &h)
		if q.Validate() == nil {
			t.Errorf("%s: valid", name)
		}
	}
	if raw, err := json.Marshal(p.LossHold); err != nil || !strings.HasPrefix(string(raw), `{"Closure":`) {
		t.Fatalf("%s, %v", raw, err)
	}
}
