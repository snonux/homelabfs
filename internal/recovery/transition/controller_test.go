package transition

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func countType(log *Log, typ uint8, code uint16) int {
	n := 0
	for _, r := range log.Records() {
		if r.Type == typ && r.Step == code {
			n++
		}
	}
	return n
}

// checkIntentBeforeComplete requires exactly one INTENT strictly before one
// COMPLETE for every key and no other record type.
func checkIntentBeforeComplete(t *testing.T, recs []Record) {
	t.Helper()
	// Intent strictly before COMPLETE for every key, one of each.
	seen := map[key]uint8{}
	for _, r := range recs {
		k := key{code: r.Step}
		if r.Instance != nil {
			k.instance = *r.Instance
		}
		switch r.Type {
		case TypeIntent:
			if seen[k] != 0 {
				t.Fatalf("second intent for %v", k)
			}
			seen[k] = TypeIntent
		case TypeComplete:
			if seen[k] != TypeIntent {
				t.Fatalf("complete without intent for %v", k)
			}
			seen[k] = TypeComplete
		default:
			t.Fatalf("unexpected record type %d", r.Type)
		}
	}
}

func TestRunReachesServingThroughEveryStep(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerSequencer)
	s, err := c.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if c.Result() != Finished || s.State != "SERVING" || s.WaitReason != "" || s.Transition == nil || s.Transition.Phase != "SERVING" || s.OperatorNeeded {
		t.Fatalf("status %+v result %v", s, c.Result())
	}
	log := c.cfg.Log
	recs := log.Records()
	if recs[0].Type != TypeAttempt || recs[len(recs)-1].Type != TypeFinished {
		t.Fatal("log must start with ATTEMPT and end with FINISHED")
	}
	checkIntentBeforeComplete(t, recs[1:len(recs)-1])
	// Central steps once; per-participant steps once per instance.
	want := 0
	for _, st := range Steps {
		n, _ := w.fake.Participants(context.Background(), Request{Step: st})
		if !st.Participant {
			n = n[:1]
		}
		want += len(n)
		if got := countType(log, TypeComplete, st.Code); got != len(n) {
			t.Fatalf("%s completed %d times, want %d", st.ID, got, len(n))
		}
	}
	if len(w.fake.performs) != want {
		t.Fatalf("performed %d keys, want %d", len(w.fake.performs), want)
	}
	if owner, ok, _ := w.store.Owner(context.Background(), volA); ok {
		t.Fatalf("finished attempt still owns the volume: %v", owner)
	}
}

func TestWaitingRetriesWithBackoffAndDedupedHolds(t *testing.T) {
	w := newWorld(t)
	reason := "report:x"
	w.fake.scripts["S4"] = script{{Hold: Waiting, Reason: reason}, {Hold: Waiting, Reason: "report:y"}, {Hold: Waiting, Reason: reason}, {}}
	c := w.begin(TriggerSequencer)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.Run(ctx); done <- err }()
	for _, d := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		if err := w.clock.AwaitTimer(ctx, d); err != nil {
			t.Fatalf("no %v backoff timer: %v", d, err)
		}
		if s := c.Status(); s.WaitReason == "" || s.Transition.Hold != "WAITING" || s.State != "RECOVERING" {
			t.Fatalf("hold not visible: %+v", s)
		}
		if err := w.clock.AdvanceTo(w.clock.Time().Add(d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	log := c.cfg.Log
	if got := countType(log, TypeHold, 52); got != 2 {
		t.Fatalf("S4 HOLD records %d, want 2 (one per distinct reason)", got)
	}
	if got := countType(log, TypeResume, 52); got != 1 {
		t.Fatalf("S4 RESUME records %d, want 1", got)
	}
	recs := log.Records()
	for i, r := range recs {
		if r.Type == TypeResume && (recs[i+1].Type != TypeComplete || recs[i+1].Step != 52) {
			t.Fatal("RESUME must immediately precede its COMPLETE")
		}
	}
	if w.fake.performs[key{attempt: testAttempt, code: 52}] != 4 {
		t.Fatalf("S4 performs %d, want 4 identical requests", w.fake.performs[key{attempt: testAttempt, code: 52}])
	}
	if c.Result() != Finished {
		t.Fatal("not finished")
	}
}

func TestWaitingIsBoundedPerRun(t *testing.T) {
	w := newWorld(t)
	w.fake.scripts["L1"] = script{{Hold: Waiting, Reason: "frontier"}}
	c := w.begin(TriggerSequencer)
	c.cfg.Backoff.Retries = 2
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan Status, 1)
	go func() { s, _ := c.Run(ctx); done <- s }()
	for _, d := range []time.Duration{time.Second, 2 * time.Second} {
		if err := w.clock.AwaitTimer(ctx, d); err != nil {
			t.Fatal(err)
		}
		_ = w.clock.AdvanceTo(w.clock.Time().Add(d))
	}
	s := <-done
	if s.WaitReason != "frontier" || s.Transition.Step != "L1" || c.Result() != Active {
		t.Fatalf("status %+v", s)
	}
	if countType(c.cfg.Log, TypeHold, 65) != 1 || countType(c.cfg.Log, TypeComplete, 65) != 0 {
		t.Fatal("WAITING must write one HOLD and never complete")
	}
}

func TestOperatorHoldStops(t *testing.T) {
	for _, h := range []Hold{NeedsOperator, Quarantined} {
		w := newWorld(t)
		w.fake.scripts["C3"] = script{{Hold: h, Reason: "close:dom"}}
		c := w.begin(TriggerCold)
		s, err := c.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !s.OperatorNeeded || s.State != "BLOCKED" || s.Transition.Hold != h.String() || s.Transition.Step != "C3" {
			t.Fatalf("%v: status %+v", h, s)
		}
		before := len(w.fake.order)
		if _, err := c.Step(context.Background()); err != nil || len(w.fake.order) != before {
			t.Fatalf("%v: an operator hold must not retry", h)
		}
	}
}

func TestCompletionOnlyFromVerifiedEvidence(t *testing.T) {
	w := newWorld(t)
	w.fake.scripts["D2"] = script{{Evidence: []Evidence{{Class: ClassFrame}}}}
	c := w.begin(TriggerSequencer)
	if _, err := c.Run(context.Background()); !errors.Is(err, ErrEvidence) {
		t.Fatalf("wrong-class evidence: %v", err)
	}
	if countType(c.cfg.Log, TypeComplete, 18) != 0 {
		t.Fatal("D2 completed from wrong-class evidence")
	}

	w = newWorld(t)
	w.fake.scripts["D2"] = script{{Evidence: []Evidence{}}}
	c = w.begin(TriggerSequencer)
	if _, err := c.Run(context.Background()); !errors.Is(err, ErrEvidence) || countType(c.cfg.Log, TypeComplete, 18) != 0 {
		t.Fatalf("empty evidence completed D2: %v", err)
	}

	w = newWorld(t)
	w.fake.verifyBad["I1"] = true
	c = w.begin(TriggerSequencer)
	c.cfg.Backoff.Retries = 0
	s, _ := c.Run(context.Background())
	if s.WaitReason != "evidence:I1" || countType(c.cfg.Log, TypeComplete, 97) != 0 {
		t.Fatalf("unverified evidence: %+v", s)
	}
}

func TestPartnerTriggerHoldsBeforeReservation(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerPartner)
	c.cfg.Backoff.Retries = 0
	s, err := c.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.WaitReason != "partner-steps" || s.Transition.Step != "D2" || s.Transition.Hold != "WAITING" {
		t.Fatalf("status %+v", s)
	}
	if w.fake.performs[key{attempt: testAttempt, code: 18}] != 0 || countType(c.cfg.Log, TypeIntent, 18) != 0 {
		t.Fatal("PARTNER attempt reached D2")
	}
	if countType(c.cfg.Log, TypeComplete, 17) != 1 {
		t.Fatal("PARTNER attempt must complete D1")
	}
}

func TestSupersededAttemptStopsAndReleases(t *testing.T) {
	for _, tc := range []struct {
		step string
		out  Outcome
	}{
		{"C1", Outcome{Superseded: true}},
		{"D5", Outcome{Members: []record.UUID{volA, volB, fill[record.UUID](0x33)}, Evidence: []Evidence{{Class: ClassAuthority}}}},
		{"D1", Outcome{Members: []record.UUID{volA}, Evidence: []Evidence{{Class: ClassAuthority}}}},
	} {
		w := newWorld(t)
		w.fake.scripts[tc.step] = script{tc.out}
		c := w.begin(TriggerSequencer)
		s, err := c.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if c.Result() != Superseded || s.Transition != nil {
			t.Fatalf("%s: result %v status %+v", tc.step, c.Result(), s)
		}
		recs := c.cfg.Log.Records()
		if recs[len(recs)-1].Type != TypeSuperseded {
			t.Fatalf("%s: last record %d", tc.step, recs[len(recs)-1].Type)
		}
		before := len(w.fake.order)
		if _, err := c.Run(context.Background()); err != nil || len(w.fake.order) != before {
			t.Fatalf("%s: a superseded attempt resumed", tc.step)
		}
		if _, ok, _ := w.store.Owner(context.Background(), volA); ok {
			t.Fatalf("%s: superseded attempt still owns volA", tc.step)
		}
	}
}

func TestOneAttemptOwnsAClosure(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.store.Create(ctx, testAttempt, launch1, testHeader(TriggerSequencer)); err != nil {
		t.Fatal(err)
	}
	other := fill[record.UUID](0x21)
	h := AttemptHeader{Trigger: TriggerSequencer, Members: []record.UUID{volB}, Predecessors: testHeader(0).Predecessors}
	if _, err := w.store.Create(ctx, other, launch1, h); !errors.Is(err, ErrOwned) {
		t.Fatalf("overlapping attempt: %v", err)
	}
	if _, err := w.store.Create(ctx, testAttempt, launch1, testHeader(TriggerSequencer)); err == nil {
		t.Fatal("attempt created twice")
	}
	h.Supersedes = []record.UUID{testAttempt}
	if _, err := w.store.Create(ctx, other, launch1, h); err != nil {
		t.Fatalf("superseding attempt: %v", err)
	}
	if owner, ok, err := w.store.Owner(ctx, volB); err != nil || !ok || owner != other {
		t.Fatalf("volB owner %v %v %v", owner, ok, err)
	}
	// The old attempt loads as superseded and never acts again.
	log, err := w.store.Load(ctx, testAttempt, launch2)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(w.config(log))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(ctx); err != nil || c.Result() != Superseded || len(w.fake.order) != 0 {
		t.Fatalf("old attempt acted: %v %v %v", err, c.Result(), w.fake.order)
	}
	if owner, _, _ := w.store.Owner(ctx, volA); owner == testAttempt {
		t.Fatal("superseded attempt still owns volA")
	}
}

func TestStatusShape(t *testing.T) {
	w := newWorld(t)
	src := record.Launch{Node: nodeY, Incarnation: fill[record.UUID](0x77)}
	n := uint64(4096)
	w.fake.scripts["M2"] = script{{Hold: Waiting, Reason: "copy", Source: &src, BytesRemaining: &n}}
	c := w.begin(TriggerSequencer)
	c.cfg.Backoff.Retries = 0
	s, _ := c.Run(context.Background())
	if s.SourceReplica == nil || s.SourceReplica.Node != nodeY.String() || s.SourceReplica.Incarnation != src.Incarnation.String() ||
		s.BytesRemaining == nil || *s.BytesRemaining != 4096 || s.Transition.Attempt != testAttempt.String() || s.Transition.Phase != "MATERIALIZING" {
		t.Fatalf("status %+v", s)
	}
}

// Review round 1, BLOCKING 1: a D1 or D5 hold has no Members and must wait,
// not supersede.
func TestDiscoveryHoldWaitsInsteadOfSuperseding(t *testing.T) {
	for _, step := range []string{"D1", "D5"} {
		w := newWorld(t)
		w.fake.scripts[step] = script{{Hold: Waiting, Reason: "discovery"}}
		c := w.begin(TriggerSequencer)
		c.cfg.Backoff.Retries = 0
		s, err := c.Run(context.Background())
		if err != nil || c.Result() != Active || s.WaitReason != "discovery" || s.Transition.Step != step {
			t.Fatalf("%s: %v result %v status %+v", step, err, c.Result(), s)
		}
	}
}

// Review round 1, BLOCKING 3: steps whose row needs several evidence
// classes complete only when each group is covered.
func TestMultiClassStepsNeedEveryGroup(t *testing.T) {
	ack := Evidence{Class: ClassAcknowledge, Digest: fill[record.Hash](1), Locator: make([]byte, 32)}
	frame := Evidence{Class: ClassFrame, Digest: fill[record.Hash](2), Locator: []byte{1}}
	att := Evidence{Class: ClassExclusion, Digest: fill[record.Hash](3)}
	for step, ev := range map[string]Evidence{"M2": ack, "M3": frame, "C2": ack, "I5": att} {
		w := newWorld(t)
		w.fake.scripts[step] = script{{Evidence: []Evidence{ev}}}
		c := w.begin(TriggerSequencer)
		c.cfg.Backoff.Retries = 0
		if _, err := c.Run(context.Background()); !errors.Is(err, ErrEvidence) {
			t.Errorf("%s completed with one class: %v", step, err)
		}
		st := Steps[stepIndex(mustStep(step).Code)]
		if countType(c.cfg.Log, TypeComplete, st.Code) != 0 {
			t.Errorf("%s wrote COMPLETE", step)
		}
	}
}

func mustStep(id string) Step {
	for _, s := range Steps {
		if s.ID == id {
			return s
		}
	}
	panic(id)
}
