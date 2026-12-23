package policy

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func uid(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

var (
	nodeA = uid(0xa)
	nodeB = uid(0xb)
	nodeC = uid(0xc)
	nodeW = uid(0xd) // outside R
	auth1 = record.Hash{1}
	auth2 = record.Hash{2}
	ready = Eligibility{InEveryR: true, AdmittedNormal: true, SourceReady: true, Barriers: true, Compatible: true, Reserve: true, Partner: true}
)

// step is one evaluation round; zero fields take the defaults below.
type step struct {
	a, b, c, w uint64
	incomplete bool
	skip       bool          // the collector skipped a round before this one
	replay     bool          // re-offer the previous round
	ineligible []record.UUID // R hosts not eligible this round
	authority  record.Hash
	blocked    string
	active     bool
	want       Action
	reason     Reason
	streak     int
	target     record.UUID
	err        bool
}

type scenario struct {
	activated time.Duration
	ended     *time.Duration
	steps     []step
}

func (sc scenario) input(s step, now time.Duration, round, last uint64) Input {
	authority := s.authority
	if authority == (record.Hash{}) {
		authority = auth1
	}
	targets := map[record.UUID]Eligibility{nodeA: ready, nodeB: ready, nodeC: ready}
	for _, n := range s.ineligible {
		e := ready
		e.Reserve = false
		targets[n] = e
	}
	return Input{
		Now: now,
		Closure: Closure{
			Authority: authority, Owner: nodeA, Activated: sc.activated, AttemptEnded: sc.ended,
			AttemptActive: s.active, Blocked: s.blocked,
		},
		Round: Round{Round: round, Last: last, Complete: !s.incomplete, Counts: []HostCount{
			{nodeA, s.a}, {nodeB, s.b}, {nodeC, s.c}, {nodeW, s.w},
		}},
		Placement: []record.UUID{nodeA, nodeB, nodeC},
		Targets:   targets,
	}
}

func (sc scenario) run(t *testing.T) []Decision {
	t.Helper()
	var st State
	var out []Decision
	round, last := uint64(0), uint64(104)
	now := 30 * time.Minute
	for i, s := range sc.steps {
		if !s.replay {
			round, last = round+1, last+1
			if s.skip {
				round, last = round+1, last+1
			}
			now += time.Minute
		}
		in := sc.input(s, now, round, last)
		d, next, err := Decide(Defaults(), st, in)
		if s.err {
			if err == nil || !errors.Is(err, ErrStale) {
				t.Fatalf("step %d: want stale error, got %v", i, err)
			}
			if !reflect.DeepEqual(next, st) {
				t.Fatalf("step %d: a stale round changed state", i)
			}
			continue
		}
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if d.Action != s.want || d.Reason != s.reason || d.Streak != s.streak {
			t.Fatalf("step %d: got %v/%v streak %d, want %v/%v streak %d", i, d.Action, d.Reason, d.Streak, s.want, s.reason, s.streak)
		}
		if s.want == Propose && (d.Target != s.target || len(d.Rounds) != 3) {
			t.Fatalf("step %d: proposal %+v", i, d)
		}
		st = next
		out = append(out, d)
	}
	return out
}

// decideCases are the deterministic SN15 policy tables.
var decideCases = map[string]scenario{
	"demand shift moves after three confirming rounds": {steps: []step{
		{a: 200, c: 50, want: Hold, reason: OwnerHottest},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, c: 256, want: Propose, reason: Proposed, streak: 3, target: nodeC},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
	}},
	"pod-origin change restarts confirmation for the new host": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, b: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, b: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, b: 256, want: Propose, reason: Proposed, streak: 3, target: nodeB},
	}},
	"noise: oscillation, small advantage and small samples never move": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, b: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 120, c: 150, want: Hold, reason: InsufficientAdvantage}, // +30 < 32
		{a: 200, c: 240, want: Hold, reason: InsufficientAdvantage}, // +40 but < 25%
		{a: 10, c: 100, want: Hold, reason: InsufficientSample},     // 110 < 128
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
	}},
	"exact thresholds count": {steps: []step{
		{a: 128, c: 160, want: Hold, reason: Confirming, streak: 1}, // +32 and exactly 25%
		{a: 0, c: 128, want: Hold, reason: Confirming, streak: 2},   // exactly 128 samples
	}},
	"incomplete round resets": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, c: 256, incomplete: true, want: Hold, reason: Incomplete},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
	}},
	"skipped round resets": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, c: 256, skip: true, want: Hold, reason: Confirming, streak: 1},
	}},
	"stale or replayed round is rejected without effect": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, c: 256, replay: true, err: true},
		{a: 64, c: 256, want: Propose, reason: Proposed, streak: 3, target: nodeC},
	}},
	"tie keeps the owner, including a tie between nonowners": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, b: 256, c: 256, want: Hold, reason: Tie},
		{a: 128, c: 128, want: Hold, reason: Tie},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
	}},
	"ineligible winner is skipped; the next eligible host still needs advantage": {steps: []step{
		{a: 64, b: 70, c: 256, ineligible: []record.UUID{nodeC}, want: Hold, reason: InsufficientAdvantage},
		{a: 64, b: 200, c: 256, ineligible: []record.UUID{nodeC}, want: Hold, reason: Confirming, streak: 1},
		{a: 64, b: 200, c: 256, ineligible: []record.UUID{nodeC}, want: Hold, reason: Confirming, streak: 2},
		{a: 64, b: 200, c: 256, want: Hold, reason: Confirming, streak: 1}, // eligibility changed: C now wins
	}},
	"eligibility change of a nonwinner resets": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, ineligible: []record.UUID{nodeB}, want: Hold, reason: Confirming, streak: 1},
	}},
	"authority change resets": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, c: 256, authority: auth2, want: Hold, reason: Confirming, streak: 1},
	}},
	"outside-R hottest host is report-only": {steps: []step{
		{a: 64, w: 512, want: Hold, reason: OwnerHottest},
		{a: 64, c: 256, w: 512, want: Hold, reason: Confirming, streak: 1},
	}},
	"closure refusal and active attempt hold": {steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, blocked: "pending reconfiguration", want: Hold, reason: Blocked},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, active: true, want: Hold, reason: AttemptActive},
	}},
}

func TestDecideTables(t *testing.T) {
	for name, sc := range decideCases {
		t.Run(name, func(t *testing.T) { sc.run(t) })
	}
}

func TestDecideTenureDelaysButKeepsConfirmation(t *testing.T) {
	scenario{activated: 24 * time.Minute, steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},
		{a: 64, c: 256, want: Hold, reason: Tenure, streak: 3},                     // 9 minutes active
		{a: 64, c: 256, want: Hold, reason: Tenure, streak: 4},                     // 10
		{a: 64, c: 256, want: Hold, reason: Tenure, streak: 5},                     // 11
		{a: 64, c: 256, want: Hold, reason: Tenure, streak: 6},                     // 12
		{a: 64, c: 256, want: Hold, reason: Tenure, streak: 7},                     // 13
		{a: 64, c: 256, want: Hold, reason: Tenure, streak: 8},                     // 14
		{a: 64, c: 256, want: Propose, reason: Proposed, streak: 9, target: nodeC}, // 15
	}}.run(t)
}

func TestDecideCooldownAfterAttempt(t *testing.T) {
	ended := 25 * time.Minute
	scenario{ended: &ended, steps: []step{
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 1},                 // 31: 6 min
		{a: 64, c: 256, want: Hold, reason: Confirming, streak: 2},                 // 32
		{a: 64, c: 256, want: Hold, reason: Cooldown, streak: 3},                   // 33
		{a: 64, c: 256, want: Hold, reason: Cooldown, streak: 4},                   // 34
		{a: 64, c: 256, want: Propose, reason: Proposed, streak: 5, target: nodeC}, // 35: 10 min
	}}.run(t)
}

func TestDecideReportsConstrainedAndIneligibleDemand(t *testing.T) {
	in := Input{
		Now:       time.Hour,
		Closure:   Closure{Authority: auth1, Owner: nodeA},
		Round:     Round{Round: 1, Last: 105, Complete: true, Counts: []HostCount{{nodeA, 64}, {nodeB, 0}, {nodeC, 256}, {nodeW, 512}}},
		Placement: []record.UUID{nodeA, nodeB, nodeC},
		Targets:   map[record.UUID]Eligibility{nodeA: ready, nodeB: ready, nodeC: {}},
	}
	d, _, err := Decide(Defaults(), State{}, in)
	if err != nil {
		t.Fatal(err)
	}
	if d.Action != Hold || d.Reason != OwnerHottest {
		t.Fatalf("decision = %+v", d)
	}
	if len(d.Constrained) != 1 || d.Constrained[0] != (HostCount{nodeW, 512}) {
		t.Fatalf("constrained = %+v", d.Constrained)
	}
	if len(d.Ineligible) != 1 || d.Ineligible[0] != (HostCount{nodeC, 256}) {
		t.Fatalf("ineligible = %+v", d.Ineligible)
	}
	if (Eligibility{}).Reason() == "" || ready.Reason() != "" {
		t.Fatal("eligibility reason")
	}
}

func TestDecideRejectsMalformedInput(t *testing.T) {
	base := func() Input {
		return Input{
			Now: time.Hour, Closure: Closure{Authority: auth1, Owner: nodeA},
			Round:     Round{Round: 1, Last: 105, Complete: true, Counts: []HostCount{{nodeA, 1}, {nodeB, 1}}},
			Placement: []record.UUID{nodeA, nodeB},
			Targets:   map[record.UUID]Eligibility{nodeA: ready, nodeB: ready},
		}
	}
	cases := map[string]func(*Input){
		"owner not counted":    func(in *Input) { in.Round.Counts = in.Round.Counts[1:] },
		"duplicate host":       func(in *Input) { in.Round.Counts[1].Node = nodeA },
		"placement not in S":   func(in *Input) { in.Placement = append(in.Placement, nodeC) },
		"zero round":           func(in *Input) { in.Round.Round = 0 },
		"window before bucket": func(in *Input) { in.Round.Last = 4 },
		"time before activation": func(in *Input) {
			in.Closure.Activated = 2 * time.Hour
		},
	}
	for name, mutate := range cases {
		in := base()
		mutate(&in)
		if _, _, err := Decide(Defaults(), State{}, in); err == nil || errors.Is(err, ErrStale) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	st := State{Round: 1, Last: 105, Now: 2 * time.Hour}
	in := base()
	in.Round.Round, in.Round.Last = 2, 106
	if _, _, err := Decide(Defaults(), st, in); !errors.Is(err, ErrStale) {
		t.Fatalf("controller time went backwards: %v", err)
	}
}

func TestNames(t *testing.T) {
	for v, want := range map[fmt.Stringer]string{Hold: "hold", Propose: "propose", Incomplete: "incomplete", NoEligible: "no-eligible",
		Tie: "tie", Confirming: "confirming", Tenure: "tenure", Cooldown: "cooldown", Proposed: "proposed", Reason(0): "unknown", Proposed + 1: "unknown"} {
		if v.String() != want {
			t.Errorf("%d is %q, want %q", v, v, want)
		}
	}
}
