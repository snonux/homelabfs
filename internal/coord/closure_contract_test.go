package coord

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// Closure volumes: id(5) from policy() plus id(20) (generation id(21)).
var closureVolumes = []fsapi.UUID{id(5), id(20)}

func closurePolicy(clusterID fsapi.UUID) Policy {
	p := policy(clusterID)
	p.Registry.Nodes = append(p.Registry.Nodes, cluster.Node{ID: id(8), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.8")}})
	p.Registry.Volumes = append(p.Registry.Volumes, cluster.Volume{ID: id(20), History: cluster.History{Generation: id(21), Configuration: id(22), Epoch: 1, CoordinatorTerm: 1}, Members: []cluster.Member{{Node: id(2), Role: cluster.Primary}, {Node: id(3), Role: cluster.Sync}, {Node: id(4), Role: cluster.Async}}})
	return p
}

func hash(b byte) string { return strings.Repeat(fmt.Sprintf("%02x", b), 32) }

func reserveRequest(attempt byte, policyRevision int64, volumes ...fsapi.UUID) ReserveRequest {
	members := make([]MemberRevision, 0, len(volumes))
	for _, v := range volumes {
		members = append(members, MemberRevision{Volume: v})
	}
	return ReserveRequest{Attempt: id(attempt), Controller: Launch{Node: id(2), Incarnation: id(30)}, Trigger: TriggerSequencer, Members: members, Predecessors: []string{hash(0xa1)}, PolicyRevision: policyRevision}
}

func activateRequest(r AttemptRecord) ActivateRequest {
	expected := make([]MemberRevision, 0, len(r.Attempt.Members))
	for _, v := range r.Attempt.Members {
		expected = append(expected, MemberRevision{Volume: v})
	}
	return ActivateRequest{Attempt: r.Attempt.Attempt, Authority: hash(0xb2), Manifest: hash(0xc3), Sequencer: Launch{Node: id(3), Incarnation: id(31)}, Partner: Launch{Node: id(2), Incarnation: id(32)}, Activations: expected}
}

func runClosureContract(t *testing.T, newFixture factory) {
	t.Helper()
	t.Run("ClosureReserveAndActivate", func(t *testing.T) { testReserveAndActivate(t, newFixture(t)) })
	t.Run("ClosureLargerInvalidatesSubset", func(t *testing.T) { testLargerInvalidatesSubset(t, newFixture(t)) })
	t.Run("ClosureRacingSubsetSuperset", func(t *testing.T) {
		for round := range 3 {
			t.Run(fmt.Sprint(round), func(t *testing.T) { testRacingSubsetSuperset(t, newFixture(t)) })
		}
	})
	t.Run("ClosureValidation", func(t *testing.T) { testClosureValidation(t, newFixture(t)) })
}

func testReserveAndActivate(t *testing.T, f fixture) {
	ctx := t.Context()
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	req := reserveRequest(40, s.Revision, closureVolumes...)
	for _, c := range []*Client{f.daemon, f.operator} {
		if _, err := c.Reserve(ctx, req); !errors.Is(err, ErrDenied) {
			t.Fatalf("non-controller reserved: %v", err)
		}
	}
	x, err := f.controller.Reserve(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Attempt.Reserved) != 2 || x.Revision <= 0 {
		t.Fatalf("reserved: %+v", x)
	}
	for i, r := range x.Attempt.Reserved {
		if r.Volume != closureVolumes[i] || r.History.Epoch != 2 || r.History.CoordinatorTerm != 2 || r.History.Configuration == id(7) || r.History.Configuration == id(22) {
			t.Fatalf("reserved history: %+v", r)
		}
		if _, err := f.daemon.GetGrant(ctx, r.Volume); !errors.Is(err, ErrNotFound) {
			t.Fatalf("reserve wrote a grant: %v", err)
		}
		got, err := f.daemon.GetReservation(ctx, r.Volume)
		if err != nil || got.Reservation.Attempt != id(40) || got.Revision != x.Revision || got.Reservation.History != r.History || len(got.Reservation.Members) != 2 {
			t.Fatalf("reservation read: %+v %v", got, err)
		}
	}
	if got, err := f.daemon.GetAttempt(ctx, id(40)); err != nil || got.Revision != x.Revision || got.Attempt.Trigger != TriggerSequencer {
		t.Fatalf("attempt read: %+v %v", got, err)
	}
	if _, err := f.controller.Allocate(ctx, Request{Volume: id(5), Owner: id(2), Incarnation: id(9), PolicyRevision: s.Revision}); !errors.Is(err, ErrConflict) {
		t.Fatalf("per-volume allocation interleaved a reservation: %v", err)
	}
	if _, err := f.daemon.Activate(ctx, activateRequest(x)); !errors.Is(err, ErrDenied) {
		t.Fatalf("daemon activated: %v", err)
	}
	a, err := f.controller.Activate(ctx, activateRequest(x))
	if err != nil {
		t.Fatal(err)
	}
	for i, g := range a.Grants {
		if g.Grant.Owner != id(3) || g.Grant.Incarnation != id(31) || g.Grant.History != x.Attempt.Reserved[i].History || g.Grant.PolicyRevision != s.Revision {
			t.Fatalf("activated grant: %+v", g)
		}
		read, err := f.daemon.GetGrant(ctx, g.Grant.Volume)
		if err != nil || read != g {
			t.Fatalf("grant read: %+v %v", read, err)
		}
		act, err := f.daemon.GetActivation(ctx, g.Grant.Volume)
		if err != nil || act.Activation.Attempt != id(40) || act.Revision != a.Revision || len(act.Activation.Lineage) != 1 || act.Activation.Lineage[0] != hash(0xa1) {
			t.Fatalf("activation read: %+v %v", act, err)
		}
	}
	if _, err := f.controller.Activate(ctx, activateRequest(x)); !errors.Is(err, ErrConflict) {
		t.Fatalf("second activation: %v", err)
	}
	if _, err := f.controller.Allocate(ctx, Request{Volume: id(5), Owner: id(2), Incarnation: id(9), PolicyRevision: s.Revision, ExpectedGrant: a.Grants[0].Revision}); !errors.Is(err, ErrConflict) {
		t.Fatalf("per-volume allocation after closure activation: %v", err)
	}
	// A later transition must cover and supersede the whole activated closure.
	if _, err := f.controller.Reserve(ctx, reserveRequest(41, s.Revision, id(5))); !errors.Is(err, ErrRediscover) {
		t.Fatalf("subset of activated closure: %v", err)
	}
	next := reserveRequest(41, s.Revision, closureVolumes...)
	next.Members[0].Revision, next.Members[1].Revision = a.Grants[0].Revision, a.Grants[1].Revision
	next.Supersedes = []fsapi.UUID{id(40)}
	y, err := f.controller.Reserve(ctx, next)
	if err != nil || y.Attempt.Reserved[0].History.Epoch != 3 {
		t.Fatalf("superseding activated closure: %+v %v", y, err)
	}
}

func testLargerInvalidatesSubset(t *testing.T, f fixture) {
	ctx := t.Context()
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	x, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, id(5)))
	if err != nil {
		t.Fatal(err)
	}
	superset := reserveRequest(41, s.Revision, closureVolumes...)
	if _, err := f.controller.Reserve(ctx, superset); !errors.Is(err, ErrRediscover) {
		t.Fatalf("superset ignored existing reservation: %v", err)
	}
	superset.Supersedes = []fsapi.UUID{id(40), id(77)}
	if _, err := f.controller.Reserve(ctx, superset); !errors.Is(err, ErrRediscover) {
		t.Fatalf("stale supersedes name accepted: %v", err)
	}
	superset.Supersedes = []fsapi.UUID{id(40)}
	y, err := f.controller.Reserve(ctx, superset)
	if err != nil {
		t.Fatal(err)
	}
	if y.Attempt.Reserved[0].History.Epoch != 3 || y.Attempt.Reserved[1].History.Epoch != 2 {
		t.Fatalf("superseding history must exceed superseded reservation: %+v", y.Attempt.Reserved)
	}
	if _, err := f.controller.Activate(ctx, activateRequest(x)); !errors.Is(err, ErrConflict) {
		t.Fatalf("superseded subset activated: %v", err)
	}
	subset := reserveRequest(42, s.Revision, id(5))
	subset.Supersedes = []fsapi.UUID{id(41)}
	if _, err := f.controller.Reserve(ctx, subset); !errors.Is(err, ErrRediscover) {
		t.Fatalf("subset superseded a larger closure: %v", err)
	}
	superset.Attempt, superset.Supersedes = id(43), []fsapi.UUID{id(40), id(41)}
	if _, err := f.controller.Reserve(ctx, superset); !errors.Is(err, ErrRediscover) {
		t.Fatalf("already superseded attempt named: %v", err)
	}
	if _, err := f.controller.Activate(ctx, activateRequest(y)); err != nil {
		t.Fatal(err)
	}
}

func testRacingSubsetSuperset(t *testing.T, f fixture) {
	ctx := t.Context()
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	subset, superset := reserveRequest(40, s.Revision, id(5)), reserveRequest(41, s.Revision, closureVolumes...)
	var wg sync.WaitGroup
	var subErr, superErr error
	start := make(chan struct{})
	wg.Go(func() { <-start; _, subErr = f.controller.Reserve(ctx, subset) })
	wg.Go(func() { <-start; _, superErr = f.controller.Reserve(ctx, superset) })
	close(start)
	wg.Wait()
	if (subErr == nil) == (superErr == nil) {
		t.Fatalf("want exactly one winner: subset %v, superset %v", subErr, superErr)
	}
	for _, err := range []error{subErr, superErr} {
		if err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrRediscover) {
			t.Fatalf("loser error: %v", err)
		}
	}
	if subErr == nil {
		// The superset discovers the subset winner and supersedes it.
		superset.Supersedes = []fsapi.UUID{id(40)}
		y, err := f.controller.Reserve(ctx, superset)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.controller.Activate(ctx, activateRequest(AttemptRecord{Attempt: Attempt{Attempt: id(40), Members: []fsapi.UUID{id(5)}}})); !errors.Is(err, ErrConflict) {
			t.Fatalf("superseded subset activated: %v", err)
		}
		if _, err := f.controller.Activate(ctx, activateRequest(y)); err != nil {
			t.Fatal(err)
		}
		return
	}
	// The subset loser can never take over part of the superset.
	subset.Supersedes = []fsapi.UUID{id(41)}
	if _, err := f.controller.Reserve(ctx, subset); !errors.Is(err, ErrRediscover) {
		t.Fatalf("subset after superset: %v", err)
	}
}

func testClosureValidation(t *testing.T, f fixture) {
	ctx := t.Context()
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	large := reserveRequest(40, s.Revision)
	for i := range 33 {
		large.Members = append(large.Members, MemberRevision{Volume: id(byte(100 + i))})
	}
	if _, err := f.controller.Reserve(ctx, large); !errors.Is(err, ErrClosureTooLarge) {
		t.Fatalf("closure too large: %v", err)
	}
	bad := []func(*ReserveRequest){
		func(r *ReserveRequest) { r.Members[0], r.Members[1] = r.Members[1], r.Members[0] },
		func(r *ReserveRequest) { r.Members[1] = r.Members[0] },
		func(r *ReserveRequest) { r.Members = nil },
		func(r *ReserveRequest) { r.Predecessors = []string{"AB"} },
		func(r *ReserveRequest) { r.Predecessors = nil },
		func(r *ReserveRequest) { r.Predecessors = []string{hash(2), hash(1)} },
		func(r *ReserveRequest) { r.Trigger = 4 },
		func(r *ReserveRequest) { r.Supersedes = []fsapi.UUID{r.Attempt} },
		func(r *ReserveRequest) { r.Attempt = fsapi.UUID{} },
		func(r *ReserveRequest) { r.Controller.Incarnation = fsapi.UUID{} },
	}
	for i, mutate := range bad {
		req := reserveRequest(40, s.Revision, closureVolumes...)
		mutate(&req)
		if _, err := f.controller.Reserve(ctx, req); err == nil {
			t.Fatalf("invalid request %d accepted", i)
		}
	}
	partner := reserveRequest(40, s.Revision, closureVolumes...)
	partner.Trigger = TriggerPartner
	if _, err := f.controller.Reserve(ctx, partner); !errors.Is(err, ErrDenied) {
		t.Fatalf("PARTNER hold took a reservation: %v", err)
	}
	if _, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, id(5), id(99))); !errors.Is(err, ErrDenied) {
		t.Fatalf("unknown member volume: %v", err)
	}
	if _, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision+100, closureVolumes...)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale policy revision: %v", err)
	}
	f.controller.newConfiguration = func() (fsapi.UUID, error) { return id(22), nil }
	if _, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, closureVolumes...)); err == nil {
		t.Fatal("installed configuration UUID reused")
	}
	f.controller.newConfiguration = nil
	x, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, closureVolumes...))
	if err != nil {
		t.Fatal(err)
	}
	badActivate := []func(*ActivateRequest){
		func(r *ActivateRequest) { r.Sequencer.Node = id(11) }, // unknown node
		func(r *ActivateRequest) { r.Sequencer.Node = id(8) },  // admitted, not a placement member
		func(r *ActivateRequest) { r.Partner.Node = r.Sequencer.Node },
		func(r *ActivateRequest) { r.Partner.Incarnation = fsapi.UUID{} },
		func(r *ActivateRequest) { r.Authority = "zz" },
		func(r *ActivateRequest) { r.Manifest = strings.ToUpper(hash(0xc3)) },
		func(r *ActivateRequest) { r.Activations = r.Activations[:1] },
		func(r *ActivateRequest) { r.Attempt = id(77) },
	}
	for i, mutate := range badActivate {
		req := activateRequest(x)
		mutate(&req)
		if _, err := f.controller.Activate(ctx, req); err == nil {
			t.Fatalf("invalid activation %d accepted", i)
		}
	}
	// A policy change after reserve fails activation closed.
	p := closurePolicy(f.operator.cluster)
	p.Registry.Revision++
	if _, err := f.operator.PutPolicy(ctx, s.Revision, p); err != nil {
		t.Fatal(err)
	}
	if _, err := f.controller.Activate(ctx, activateRequest(x)); !errors.Is(err, ErrConflict) {
		t.Fatalf("activation under changed policy: %v", err)
	}
}

func TestMemoryClosureUnknownReserveOutcome(t *testing.T) {
	m, _ := NewMemory(id(1))
	op, _ := m.Connect(Operator)
	control, _ := m.Connect(Controller)
	t.Cleanup(func() { _ = op.Close(); _ = control.Close() })
	ctx := t.Context()
	s, err := op.PutPolicy(ctx, 0, closurePolicy(id(1)))
	if err != nil {
		t.Fatal(err)
	}
	control.LoseNextCommitReply()
	if _, err := control.Reserve(ctx, reserveRequest(40, s.Revision, closureVolumes...)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("lost reply: %v", err)
	}
	x, err := control.GetAttempt(ctx, id(40))
	if err != nil {
		t.Fatalf("committed attempt not reconcilable: %v", err)
	}
	if _, err := control.Reserve(ctx, reserveRequest(40, s.Revision, closureVolumes...)); err == nil {
		t.Fatal("blind retry duplicated the reservation")
	}
	control.LoseNextCommitReply()
	if _, err := control.Activate(ctx, activateRequest(x)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("lost activate reply: %v", err)
	}
	for _, v := range closureVolumes {
		if a, err := control.GetActivation(ctx, v); err != nil || a.Activation.Attempt != id(40) {
			t.Fatalf("activation not reconcilable: %+v %v", a, err)
		}
	}
}
