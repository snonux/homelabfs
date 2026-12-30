package coord

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func runWithdrawalContract(t *testing.T, newFixture factory) {
	t.Helper()
	t.Run("Withdrawal", func(t *testing.T) { testRecordWithdrawal(t, newFixture(t)) })
	t.Run("WithdrawalBesideAnAttempt", func(t *testing.T) { testWithdrawalBesideAnAttempt(t, newFixture(t)) })
	t.Run("WithdrawalArguments", func(t *testing.T) { testWithdrawalArguments(t, newFixture(t)) })
}

// withdrawn is the withdrawal of node 4 under the authority of firstOf.
func withdrawn(f fixture, request uint64) Withdrawal {
	return Withdrawal{Format: 1, Cluster: f.daemon.cluster, Volume: id(5), Node: Launch{id(4), id(33)}, Authority: hash(0xa1), Request: request, Ordinal: request + 1}
}

func gateLook(t *testing.T, c *Client) GateLook {
	t.Helper()
	look, err := c.GateLook(t.Context(), id(5), id(4))
	if err != nil {
		t.Fatal(err)
	}
	return look
}

func registered(t *testing.T, f fixture) (GateLook, Snapshot) {
	t.Helper()
	p := policy(f.operator.cluster)
	if _, err := register(t, f, p, firstOf(p)); err != nil {
		t.Fatal(err)
	}
	s, err := f.daemon.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return gateLook(t, f.daemon), s
}

func testRecordWithdrawal(t *testing.T, f fixture) {
	if look := gateLook(t, f.daemon); look.Grant != nil || look.Activation != nil || look.Reservation != nil || look.Withdrawal != nil {
		t.Fatalf("an empty store has %+v", look)
	}
	look, _ := registered(t, f)
	if look.Grant == nil || look.Activation == nil || look.Reservation != nil || look.Withdrawal != nil || look.Revision < look.Grant.Revision {
		t.Fatalf("%+v", look)
	}
	w := withdrawn(f, 2)
	for _, c := range []*Client{f.daemon, f.operator} {
		if err := c.RecordWithdrawal(t.Context(), look, w); !errors.Is(err, ErrDenied) {
			t.Fatalf("without the right: %v", err)
		}
	}
	if err := f.controller.RecordWithdrawal(t.Context(), look, w); err != nil {
		t.Fatal(err)
	}
	first := gateLook(t, f.daemon)
	if first.Withdrawal == nil || first.Withdrawal.Withdrawal != w || first.Grant.Revision != look.Grant.Revision {
		t.Fatalf("%+v", first)
	}
	// The same again writes nothing; what was looked at before the first one is out of date.
	if err := f.controller.RecordWithdrawal(t.Context(), first, w); err != nil {
		t.Fatal(err)
	}
	if again := gateLook(t, f.daemon); again.Revision != first.Revision {
		t.Fatalf("the store moved from %d to %d", first.Revision, again.Revision)
	}
	if err := f.controller.RecordWithdrawal(t.Context(), look, withdrawn(f, 4)); !errors.Is(err, ErrConflict) {
		t.Fatalf("an old look: %v", err)
	}
	if err := f.controller.RecordWithdrawal(t.Context(), first, withdrawn(f, 4)); err != nil {
		t.Fatal(err)
	}
	if other, err := f.daemon.GateLook(t.Context(), id(5), id(3)); err != nil || other.Withdrawal != nil {
		t.Fatalf("another node has it too: %+v, %v", other, err)
	}
}

// An attempt that was reserved after the look, or activated, takes the withdrawal with it. The
// grant alone does not tell of a reservation.
func testWithdrawalBesideAnAttempt(t *testing.T, f fixture) {
	look, s := registered(t, f)
	if _, err := f.controller.Reserve(t.Context(), ReserveRequest{Attempt: id(40), Controller: Launch{id(3), id(32)}, Trigger: TriggerSequencer,
		Members: []MemberRevision{{id(5), look.Grant.Revision}}, Predecessors: []string{hash(0xa1)}, PolicyRevision: s.Revision}); err != nil {
		t.Fatal(err)
	}
	if err := f.controller.RecordWithdrawal(t.Context(), look, withdrawn(f, 2)); !errors.Is(err, ErrConflict) {
		t.Fatalf("beside a reservation: %v", err)
	}
	reserved := gateLook(t, f.daemon)
	if reserved.Reservation == nil || reserved.Reservation.Reservation.Attempt != id(40) || reserved.Grant.Revision != look.Grant.Revision || reserved.Withdrawal != nil {
		t.Fatalf("%+v", reserved)
	}
	if _, err := f.controller.Activate(t.Context(), ActivateRequest{Attempt: id(40), Authority: hash(0xa2), Manifest: hash(0xb1), Sequencer: Launch{id(3), id(32)}, Partner: Launch{id(4), id(33)},
		Activations: []MemberRevision{{id(5), look.Activation.Revision}}}); err != nil {
		t.Fatal(err)
	}
	for name, l := range map[string]GateLook{"the look before": reserved, "a fresh look": gateLook(t, f.daemon)} {
		if err := f.controller.RecordWithdrawal(t.Context(), l, withdrawn(f, 2)); !errors.Is(err, ErrConflict) {
			t.Fatalf("beside an activation, %s: %v", name, err)
		}
	}
}

func testWithdrawalArguments(t *testing.T, f fixture) {
	look, _ := registered(t, f)
	for name, change := range map[string]func(*Withdrawal){
		"cluster":     func(w *Withdrawal) { w.Cluster = id(77) },
		"incarnation": func(w *Withdrawal) { w.Node.Incarnation = fsapi.UUID{} },
		"authority":   func(w *Withdrawal) { w.Authority = "A" },
		"request":     func(w *Withdrawal) { w.Request = 0 },
		"ordinal":     func(w *Withdrawal) { w.Ordinal = w.Request },
		"format":      func(w *Withdrawal) { w.Format = 2 },
	} {
		w := withdrawn(f, 2)
		change(&w)
		if err := f.controller.RecordWithdrawal(t.Context(), look, w); !errors.Is(err, ErrDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w := withdrawn(f, 2)
	w.Authority = hash(0xa2)
	if err := f.controller.RecordWithdrawal(t.Context(), look, w); !errors.Is(err, ErrConflict) {
		t.Errorf("another authority: %v", err)
	}
	if got := gateLook(t, f.daemon); got.Withdrawal != nil {
		t.Errorf("recorded %+v", got.Withdrawal)
	}
}

// A lost answer is not a lost write: the next look has it.
func TestRecordWithdrawalLostAnswer(t *testing.T) {
	m, op, ctl := firstMemory(t)
	d, err := m.Connect(Daemon)
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{operator: op.Client, controller: ctl.Client, daemon: d.Client}
	look, _ := registered(t, f)
	ctl.LoseNextCommitReply()
	if err := f.controller.RecordWithdrawal(t.Context(), look, withdrawn(f, 2)); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if look = gateLook(t, f.daemon); look.Withdrawal == nil {
		t.Fatal("nothing is recorded")
	}
	if err := f.controller.RecordWithdrawal(t.Context(), look, withdrawn(f, 2)); err != nil {
		t.Fatal(err)
	}
	m.SetQuorum(false)
	if _, err := f.daemon.GateLook(t.Context(), id(5), id(4)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("without a quorum: %v", err)
	}
}
