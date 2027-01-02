package coord

import (
	"encoding/json"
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
	t.Run("ClosurePartnerReserves", func(t *testing.T) { testPartnerReserves(t, newFixture(t)) })
	t.Run("ClosurePlacementReserves", func(t *testing.T) { testPlacementReserves(t, newFixture(t)) })
	t.Run("ClosureCommonCounters", func(t *testing.T) { testCommonCounters(t, newFixture(t)) })
	t.Run("ClosureIntegrityGuards", func(t *testing.T) { testIntegrityGuards(t, newFixture(t)) })
	t.Run("Observe", func(t *testing.T) { testObserve(t, newFixture(t)) })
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
	// P1a common counters: every member gets the closure maximum plus one,
	// including the superseded reservation of id(5).
	for _, r := range y.Attempt.Reserved {
		if r.History.Epoch != 3 || r.History.CoordinatorTerm != 3 {
			t.Fatalf("superseding attempt must use common counters above the superseded reservation: %+v", y.Attempt.Reserved)
		}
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
		func(r *ReserveRequest) { r.Trigger = TriggerAdmit + 1 },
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
		func(r *ActivateRequest) { r.Copies = []fsapi.UUID{r.Partner.Node, id(8)} }, // the sequencer keeps no copy
		func(r *ActivateRequest) { r.Copies = []fsapi.UUID{r.Sequencer.Node, id(8)} },
		func(r *ActivateRequest) { r.Copies = []fsapi.UUID{r.Sequencer.Node, r.Partner.Node, id(11)} }, // unknown node
		func(r *ActivateRequest) {
			r.Copies, r.Sequencer.Node = []fsapi.UUID{r.Sequencer.Node, r.Partner.Node}, id(8)
		},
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
	// A blind retry must not read as "rediscover, nothing written": the
	// attempt itself already holds the reservation.
	if _, err := control.Reserve(ctx, reserveRequest(40, s.Revision, closureVolumes...)); !errors.Is(err, ErrConflict) || errors.Is(err, ErrRediscover) {
		t.Fatalf("blind retry of a committed attempt: %v", err)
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

// testCommonCounters pins Takeover.md P1a: one transition gives every member
// E = 1 + max(Epoch) and T = 1 + max(CoordinatorTerm) over the closure, even
// when the maxima come from different members.
func testCommonCounters(t *testing.T, f fixture) {
	ctx := t.Context()
	p := closurePolicy(f.operator.cluster)
	p.Registry.Volumes[0].History.Epoch, p.Registry.Volumes[0].History.CoordinatorTerm = 7, 2
	p.Registry.Volumes[1].History.Epoch, p.Registry.Volumes[1].History.CoordinatorTerm = 4, 9
	s, err := f.operator.PutPolicy(ctx, 0, p)
	if err != nil {
		t.Fatal(err)
	}
	x, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, closureVolumes...))
	if err != nil {
		t.Fatal(err)
	}
	if x.Attempt.Reserved[0].History.Configuration == x.Attempt.Reserved[1].History.Configuration {
		t.Fatal("members share a configuration UUID")
	}
	for _, r := range x.Attempt.Reserved {
		if r.History.Epoch != 8 || r.History.CoordinatorTerm != 10 {
			t.Fatalf("member %s: want common (8, 10), got %+v", r.Volume, r.History)
		}
	}
	a, err := f.controller.Activate(ctx, activateRequest(x))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range a.Grants {
		if g.Grant.History.Epoch != 8 || g.Grant.History.CoordinatorTerm != 10 {
			t.Fatalf("activated grant without common counters: %+v", g.Grant)
		}
	}
}

// testIntegrityGuards covers the guards no other case reaches: repeated
// configuration UUIDs inside one attempt, a reservation that disagrees with
// its attempt record, and reuse of an attempt UUID on a disjoint member set.
func testIntegrityGuards(t *testing.T, f fixture) {
	ctx := t.Context()
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	f.controller.newConfiguration = func() (fsapi.UUID, error) { return id(60), nil }
	if _, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, closureVolumes...)); err == nil {
		t.Fatal("one configuration UUID reserved for two members")
	}
	f.controller.newConfiguration = nil
	x, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, id(5)))
	if err != nil {
		t.Fatal(err)
	}
	// The immutable attempt record must not be overwritten by a disjoint reuse.
	if _, err := f.controller.Reserve(ctx, reserveRequest(40, s.Revision, id(20))); !errors.Is(err, ErrConflict) {
		t.Fatalf("attempt UUID reused on a disjoint closure: %v", err)
	}
	if got, err := f.controller.GetAttempt(ctx, id(40)); err != nil || got.Revision != x.Revision || len(got.Attempt.Members) != 1 {
		t.Fatalf("attempt record changed: %+v %v", got, err)
	}
	// Tamper with reservations/<id(5)>: same attempt, different history.
	tampered := Reservation{Format: 1, Cluster: f.controller.cluster, Volume: id(5), Attempt: id(40), Members: []fsapi.UUID{id(5)}, History: x.Attempt.Reserved[0].History}
	tampered.History.Epoch++
	data, err := encode(tampered)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.controller.store.commit(ctx, nil, []update{{f.controller.reservationKey(id(5)), data}}); err != nil {
		t.Fatal(err)
	}
	superset := reserveRequest(41, s.Revision, closureVolumes...)
	superset.Supersedes = []fsapi.UUID{id(40)}
	if _, err := f.controller.Reserve(ctx, superset); err == nil || errors.Is(err, ErrRediscover) {
		t.Fatalf("inconsistent reservation accepted or misreported: %v", err)
	}
}

// TestMemoryClosureReserveCompare forces the interleaving in which another
// attempt reserves a shared member between this attempt's reads and its
// commit, so the reserve transaction's reservation compare alone decides.
func TestMemoryClosureReserveCompare(t *testing.T) {
	m, _ := NewMemory(id(1))
	op, _ := m.Connect(Operator)
	first, _ := m.Connect(Controller)
	second, _ := m.Connect(Controller)
	t.Cleanup(func() { _ = op.Close(); _ = first.Close(); _ = second.Close() })
	ctx := t.Context()
	s, err := op.PutPolicy(ctx, 0, closurePolicy(id(1)))
	if err != nil {
		t.Fatal(err)
	}
	var subErr error
	second.connection.beforeCommit = func() {
		second.connection.beforeCommit = nil
		_, subErr = first.Reserve(ctx, reserveRequest(40, s.Revision, id(5)))
	}
	if _, err := second.Reserve(ctx, reserveRequest(41, s.Revision, closureVolumes...)); !errors.Is(err, ErrConflict) {
		t.Fatalf("superset committed over an interleaved subset: %v", err)
	}
	if subErr != nil {
		t.Fatal(subErr)
	}
	if r, err := first.GetReservation(ctx, id(5)); err != nil || r.Reservation.Attempt != id(40) {
		t.Fatalf("winner: %+v %v", r, err)
	}
	if _, err := first.GetReservation(ctx, id(20)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("loser wrote a reservation: %v", err)
	}
}

// testPartnerReserves: a PARTNER attempt runs D2 as written (Takeover.md
// RC02b), so the reservation is taken, reads back with trigger 2 and is
// activated like any other.
func testPartnerReserves(t *testing.T, f fixture) {
	ctx := t.Context()
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	partner := reserveRequest(40, s.Revision, closureVolumes...)
	partner.Trigger = TriggerPartner
	x, err := f.controller.Reserve(ctx, partner)
	if err != nil {
		t.Fatalf("PARTNER reservation: %v", err)
	}
	got, err := f.controller.GetAttempt(ctx, id(40))
	if err != nil || got.Attempt.Trigger != TriggerPartner {
		t.Fatalf("read back: %v %+v", err, got.Attempt)
	}
	if _, err := f.controller.Activate(ctx, activateRequest(x)); err != nil {
		t.Fatalf("PARTNER activation: %v", err)
	}
}

// EM21: PLACEMENT and ADMIT reserve the whole closure like every trigger, and
// a PLACEMENT re-install supersedes the stuck placement attempt with higher
// common counters.
func testPlacementReserves(t *testing.T, f fixture) {
	ctx := t.Context()
	s, err := f.operator.PutPolicy(ctx, 0, closurePolicy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	admit := reserveRequest(41, s.Revision, closureVolumes...)
	admit.Trigger = TriggerAdmit
	x, err := f.controller.Reserve(ctx, admit)
	if err != nil {
		t.Fatalf("ADMIT reservation: %v", err)
	}
	if got, err := f.controller.GetAttempt(ctx, id(41)); err != nil || got.Attempt.Trigger != TriggerAdmit {
		t.Fatalf("read back: %v %+v", err, got.Attempt)
	}
	second := reserveRequest(42, s.Revision, closureVolumes...)
	second.Trigger = TriggerPlacement
	if _, err := f.controller.Reserve(ctx, second); !errors.Is(err, ErrRediscover) {
		t.Fatalf("second attempt without Supersedes: %v, want ErrRediscover", err)
	}
	replace := reserveRequest(43, s.Revision, closureVolumes...)
	replace.Supersedes = []fsapi.UUID{id(41)}
	if replace.Trigger = TriggerRollback; replace.validate() == nil {
		t.Fatal("a rollback is reserved here")
	}
	replace.Trigger = TriggerReplace
	if _, err := f.controller.Reserve(ctx, replace); err != nil {
		t.Fatalf("a new partner beside its sequencer: %v", err)
	}
	if got, err := f.controller.GetAttempt(ctx, id(43)); err != nil || got.Attempt.Trigger != TriggerReplace {
		t.Fatalf("read back: %v %+v", err, got.Attempt)
	}
	second.Supersedes = []fsapi.UUID{id(43)}
	y, err := f.controller.Reserve(ctx, second)
	if err != nil {
		t.Fatalf("PLACEMENT re-install reservation: %v", err)
	}
	if y.Attempt.Reserved[0].History.Epoch <= x.Attempt.Reserved[0].History.Epoch {
		t.Fatalf("superseding epoch %d not above %d", y.Attempt.Reserved[0].History.Epoch, x.Attempt.Reserved[0].History.Epoch)
	}
	if _, err := f.controller.Activate(ctx, activateRequest(x)); err == nil {
		t.Fatal("superseded ADMIT attempt activated")
	}
	if _, err := f.controller.Activate(ctx, activateRequest(y)); err != nil {
		t.Fatalf("PLACEMENT activation: %v", err)
	}
}

// The evidence of D2 is made from the decoded records. It has to be of the very bytes that are stored
// under these keys.
func TestAttemptAndReservationAreStoredAsTheyMarshal(t *testing.T) {
	m, err := NewMemory(id(1))
	if err != nil {
		t.Fatal(err)
	}
	operator, err1 := m.Connect(Operator)
	controller, err2 := m.Connect(Controller)
	s, err3 := operator.PutPolicy(t.Context(), 0, policy(id(1)))
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	rec, err := controller.Reserve(t.Context(), ReserveRequest{Attempt: id(40), Controller: Launch{Node: id(2), Incarnation: id(30)}, Trigger: TriggerSequencer,
		Members: []MemberRevision{{Volume: id(5)}}, Predecessors: []string{hash(0xa1)}, PolicyRevision: s.Revision})
	if err != nil {
		t.Fatal(err)
	}
	a, err1 := controller.GetAttempt(t.Context(), id(40))
	r, err2 := controller.GetReservation(t.Context(), id(5))
	if err := errors.Join(err1, err2); err != nil || a.Revision != rec.Revision || r.Revision != rec.Revision {
		t.Fatal(err, a.Revision, r.Revision)
	}
	for key, v := range map[string]any{AttemptKey(id(1), id(40)): a.Attempt, ReservationKey(id(1), id(5)): r.Reservation} {
		want, err := json.Marshal(v)
		got, err2 := controller.store.get(t.Context(), key)
		if err := errors.Join(err, err2); err != nil || string(got.bytes) != string(want) {
			t.Fatalf("%s: %v\n%s\n%s", key, err, got.bytes, want)
		}
	}
}
