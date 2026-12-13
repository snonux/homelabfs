package transition

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// partnerIDs is the RC02b step set of a PARTNER attempt in table order
// (Takeover.md, "Partner-trigger step scoping (RC02b)").
var partnerIDs = []string{"D1", "D2", "D3", "D4", "D5", "C2", "C4", "S3", "L2", "M1", "M2", "M3", "M4",
	"I6", "I7", "I8", "I9", "I10", "I1", "I2", "I3", "I4", "V1"}

func ids(steps []Step) []string {
	out := make([]string, 0, len(steps))
	for _, s := range steps {
		out = append(out, s.ID)
	}
	return out
}

func TestPartnerStepSet(t *testing.T) {
	got := StepsFor(TriggerPartner)
	if !slices.Equal(ids(got), partnerIDs) {
		t.Fatalf("PARTNER steps %v", ids(got))
	}
	codes := map[string]uint16{"I6": 102, "I7": 103, "I8": 104, "I9": 105, "I10": 106}
	var perPart []string
	for _, s := range got {
		if c, ok := codes[s.ID]; ok && s.Code != c {
			t.Fatalf("%s code %d, want %d", s.ID, s.Code, c)
		}
		if s.Participant {
			perPart = append(perPart, s.ID)
		}
	}
	want := []string{"D3", "D4", "C2", "M2", "M3", "M4", "I6", "I7", "I8", "I9", "I10", "I2", "I3", "V1"}
	if !slices.Equal(perPart, want) {
		t.Fatalf("PARTNER per-participant steps %v", perPart)
	}
	if n := len(ControllerPointsFor(TriggerPartner)); n != 92 {
		t.Fatalf("PARTNER controller failpoints %d, want 92", n)
	}
	for _, tr := range []Trigger{TriggerSequencer, TriggerCold} {
		if !slices.Equal(ids(StepsFor(tr)), ids(Steps)) || len(ControllerPointsFor(tr)) != 104 {
			t.Fatalf("trigger %d step set changed", tr)
		}
	}
	// PARTNER scopes C2 and S3 to A's acknowledgement (RC02b rows).
	for _, s := range got {
		if (s.ID == "C2" || s.ID == "S3") && !slices.EqualFunc(s.Classes, [][]uint8{{ClassAcknowledge}}, slices.Equal) {
			t.Fatalf("PARTNER %s classes %v", s.ID, s.Classes)
		}
	}
}

func TestPartnerRunsRC02bStepsToServing(t *testing.T) {
	w := newWorld(t)
	c := w.begin(TriggerPartner)
	s, err := c.Run(context.Background())
	if err != nil || c.Result() != Finished || s.State != "SERVING" {
		t.Fatalf("%v %v %+v", err, c.Result(), s)
	}
	var order []string
	for _, id := range w.fake.order {
		if len(order) == 0 || order[len(order)-1] != id {
			order = append(order, id)
		}
	}
	if !slices.Equal(order, partnerIDs) {
		t.Fatalf("performed %v", order)
	}
	recs := c.cfg.Log.Records()
	checkIntentBeforeComplete(t, recs[1:len(recs)-1])
	// I7 without an instance: one INTENT and one COMPLETE without Instance.
	for _, r := range recs {
		if r.Step == 103 && r.Instance != nil {
			t.Fatal("I7 without a W head slot wrote an instance")
		}
	}
	if countType(c.cfg.Log, TypeComplete, 103) != 1 || countType(c.cfg.Log, TypeIntent, 103) != 1 {
		t.Fatal("I7 must write one INTENT and one COMPLETE")
	}
	for _, code := range []uint16{33, 35, 49, 50, 52, 53, 65, 101} {
		if countType(c.cfg.Log, TypeIntent, code) != 0 {
			t.Fatalf("PARTNER ran step %d", code)
		}
	}
}

func TestPartnerI7WithHeadSlotInstance(t *testing.T) {
	w := newWorld(t)
	w.fake.i7 = []record.UUID{nodeY}
	c := w.begin(TriggerPartner)
	if _, err := c.Run(context.Background()); err != nil || c.Result() != Finished {
		t.Fatalf("%v %v", err, c.Result())
	}
	n := 0
	for _, r := range c.cfg.Log.Records() {
		if r.Step == 103 {
			if r.Instance == nil || *r.Instance != nodeY {
				t.Fatalf("I7 record %+v", r)
			}
			n++
		}
	}
	if n != 2 {
		t.Fatalf("I7 records %d, want INTENT and COMPLETE at W", n)
	}

	w = newWorld(t)
	w.fake.i7 = []record.UUID{nodeX, nodeY}
	c = w.begin(TriggerPartner)
	c.cfg.Backoff.Retries = 0
	if _, err := c.Run(context.Background()); err == nil || countType(c.cfg.Log, TypeIntent, 103) != 0 {
		t.Fatalf("I7 with two instances ran: %v", err)
	}
}

// A PARTNER W head slot that is partitioned leaves I7 in
// WAITING(origin-close); no timeout frees it.
func TestPartnerOriginCloseWaits(t *testing.T) {
	w := newWorld(t)
	w.fake.i7 = []record.UUID{nodeY}
	w.fake.scripts["I7"] = script{{Hold: Waiting, Reason: "origin-close"}}
	c := w.begin(TriggerPartner)
	c.cfg.Backoff.Retries = 0
	s, err := c.Run(context.Background())
	if err != nil || s.WaitReason != "origin-close" || s.Transition.Step != "I7" || c.Result() != Active {
		t.Fatalf("%v %+v", err, s)
	}
	if countType(c.cfg.Log, TypeComplete, 103) != 0 || countType(c.cfg.Log, TypeIntent, 104) != 0 {
		t.Fatal("I7 completed or I8 ran while W was partitioned")
	}
}

// TestPartnerCrashAtEveryFailpointResumesSameAttempt is the PARTNER half
// of RC13: each of the 92 controller failpoints, then resume to SERVING.
func TestPartnerCrashAtEveryFailpointResumesSameAttempt(t *testing.T) {
	points := ControllerPointsFor(TriggerPartner)
	for i, p := range points {
		t.Run(p, func(t *testing.T) {
			w := newWorld(t)
			if i%2 == 1 {
				w.fake.i7 = []record.UUID{nodeY}
			}
			w.fail = p
			c := w.begin(TriggerPartner)
			if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
				t.Fatalf("failpoint not reached: %v", err)
			}
			c = w.crash()
			s, err := c.Run(context.Background())
			if err != nil || c.Result() != Finished || s.State != "SERVING" {
				t.Fatalf("resume: %v %v %+v", err, c.Result(), s)
			}
			if len(w.fake.attempts) != 1 {
				t.Fatalf("recovery IDs used: %v", w.fake.attempts)
			}
			for k, n := range w.fake.performs {
				if n > 2 {
					t.Fatalf("key %v performed %d times", k, n)
				}
			}
		})
	}
}

// A record of a step outside the attempt's trigger set fails closed on load.
func TestStepOutsideTriggerSetFailsClosed(t *testing.T) {
	ctx := context.Background()
	inst := nodeX
	for name, tc := range map[string]struct {
		trigger Trigger
		r       Record
	}{
		"I6 in SEQUENCER":       {TriggerSequencer, Record{Type: TypeIntent, Step: 102, Instance: &inst}},
		"I7 in COLD":            {TriggerCold, Record{Type: TypeIntent, Step: 103}},
		"C1 in PARTNER":         {TriggerPartner, Record{Type: TypeIntent, Step: 33, Instance: &inst}},
		"I5 in PARTNER":         {TriggerPartner, Record{Type: TypeIntent, Step: 101, Instance: &inst}},
		"I7 both forms PARTNER": {TriggerPartner, Record{Type: TypeIntent, Step: 103}},
	} {
		w := newWorld(t)
		log, err := w.store.Create(ctx, testAttempt, launch1, testHeader(tc.trigger))
		if err != nil {
			t.Fatal(err)
		}
		if name == "I7 both forms PARTNER" {
			if err := log.commit(ctx, Record{Type: TypeIntent, Step: 103, Instance: &inst}); err != nil {
				t.Fatal(err)
			}
		}
		if err := log.commit(ctx, tc.r); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := w.store.Load(ctx, testAttempt, launch2); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: loaded: %v", name, err)
		}
	}
}

func TestCodecI7InstanceOptional(t *testing.T) {
	a, _ := goldenRecords()
	prev := fill[record.Hash](0xaa)
	for _, tc := range []struct {
		step uint16
		inst bool
		ok   bool
	}{{103, false, true}, {103, true, true}, {102, false, false}, {104, false, false}, {105, true, true}} {
		r := Record{Cluster: a.Cluster, Attempt: a.Attempt, Ordinal: 2, Previous: &prev, Controller: a.Controller, Type: TypeIntent, Step: tc.step}
		if tc.inst {
			id := fill[record.UUID](0x77)
			r.Instance = &id
		}
		raw, err := Encode(r)
		if (err == nil) != tc.ok {
			t.Fatalf("step %d instance %v: encode %v", tc.step, tc.inst, err)
		}
		if err == nil {
			if _, err := Decode(raw); err != nil {
				t.Fatalf("step %d: decode %v", tc.step, err)
			}
		}
	}
}

// The RC12 Materialize and Install implement SEQUENCER/COLD scopes only:
// a PARTNER attempt wired to them fails closed at M1 instead of choosing a
// SEQUENCER pair (RC02b fixes A' = A, which RC12's ranking does not).
func TestRC12ActionsRefusePartnerScope(t *testing.T) {
	w := newRC12World(t)
	h := rc12Header(t)
	h.Trigger = TriggerPartner
	log, err := w.store.Create(context.Background(), testAttempt, launch1, h)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(w.config(log))
	if err != nil {
		t.Fatal(err)
	}
	c.cfg.Backoff.Retries = 0
	if _, err := c.Run(context.Background()); !errors.Is(err, ErrPlan) {
		t.Fatalf("PARTNER through RC12 actions: %v", err)
	}
	if countType(log, TypeComplete, 81) != 0 {
		t.Fatal("RC12 M1 completed for a PARTNER attempt")
	}
	in, _ := NewInstall(InstallConfig{Log: log, Nodes: w.nodes, Activator: w.nodes, Successors: w.nodes})
	for _, code := range []uint16{102, 103, 104, 105, 106} {
		st, _ := StepByCode(code)
		if _, err := in.Perform(context.Background(), Request{Attempt: testAttempt, Header: h, Step: st}); !errors.Is(err, ErrPlan) {
			t.Fatalf("Install ran %s: %v", st.ID, err)
		}
	}
}

// An I7 action whose instance answer changes after an INTENT of the other
// form holds for the operator instead of running I7 in both forms.
func TestPartnerI7FormChangeNeedsOperator(t *testing.T) {
	w := newWorld(t)
	w.fail = "I7.after-intent"
	c := w.begin(TriggerPartner)
	if _, err := c.Run(context.Background()); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	c = w.crash()
	w.fake.i7 = []record.UUID{nodeY}
	s, err := c.Run(context.Background())
	if err != nil || !s.OperatorNeeded || s.WaitReason != "origin-close-instance" || s.Transition.Step != "I7" {
		t.Fatalf("%v %+v", err, s)
	}
	if w.fake.performs[key{attempt: testAttempt, code: 103, instance: nodeY}] != 0 {
		t.Fatal("I7 ran at W after an instance-less INTENT")
	}
	// The HOLD record carries no instance, so the log still loads.
	if _, err := w.store.Load(context.Background(), testAttempt, launch2); err != nil {
		t.Fatalf("held log: %v", err)
	}
}
