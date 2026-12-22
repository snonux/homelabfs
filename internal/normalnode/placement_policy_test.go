package normalnode

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/policy"
)

// proven stands in for the sources that do not exist yet: every fact about
// every host is shown.
func proven(_ record.UUID, e *policy.Eligibility) {
	e.SourceReady, e.Barriers, e.Compatible, e.Reserve, e.Partner = true, true, true, true, true
}

// policyWorld has C as the hottest host and every host eligible. Its counters
// saw their authority at the start of bucket 100.
func policyWorld(t *testing.T, seed uint64) *exchangeWorld {
	e := allRoles(t, seed)
	e.x[roleA].prove = proven
	return e
}

// minutes runs buckets from to upTo with demand from C and returns the reason
// of the round that closed at the start of each.
func (e *exchangeWorld) minutes(from, upTo uint64) (out []policy.Reason) {
	e.t.Helper()
	for b := from; b <= upTo; b++ {
		e.at(b)
		var reason policy.Reason
		if rs := e.rounds(); len(rs) > 0 && rs[len(rs)-1].Last == b-3 {
			d := rs[len(rs)-1].decision
			if d == nil {
				e.t.Fatalf("bucket %d: no decision: %v", b, e.x[roleA].lastErr)
			}
			reason = d.Reason
			if (d.Action == policy.Propose) != (reason == policy.Proposed) || d.Action == policy.Propose && d.Target != e.nodes[roleC].launch.Node {
				e.t.Fatalf("bucket %d: %+v", b, d)
			}
		}
		out = append(out, reason)
		e.demand(roleC, 40)
	}
	return out
}

func repeat(r policy.Reason, n int) []policy.Reason { return slices.Repeat([]policy.Reason{r}, n) }

// A proposes C after three complete rounds and the full tenure, both counted
// from when this lifetime first saw the authority, and again every three
// rounds. Nothing acts on it: no message but summaries, the same authority.
func TestPlacementPolicyProposesOnly(t *testing.T) {
	e := policyWorld(t, 21)
	installed := e.nodes[roleA].r.generation
	other := func() int {
		e.n.mu.Lock()
		n := len(e.n.wires)
		e.n.mu.Unlock()
		return n - len(e.summaries()) - e.acknowledgements()
	}
	before := other()
	got := e.minutes(101, 118)
	want := slices.Concat(repeat(0, 1), repeat(policy.Incomplete, 5), // windows 99 to 103
		[]policy.Reason{policy.Confirming, policy.Confirming}, repeat(policy.Tenure, 6), // 104 to 111
		[]policy.Reason{policy.Proposed, policy.Confirming, policy.Confirming, policy.Proposed}) // 112, 15 minutes after bucket 100
	if !slices.Equal(got, want) {
		t.Fatalf("decisions %v, want %v", got, want)
	}
	if other() != before || e.nodes[roleA].r.generation != installed {
		t.Fatalf("a proposal did something: %d messages, were %d", other(), before)
	}
	for i, n := range e.nodes {
		if b, ok := n.r.placementBinding(placementBinding{}); !ok || b.sequencer != e.nodes[roleA].launch {
			t.Fatalf("role %d follows %v", i, b.sequencer)
		}
	}
}

// The full tenure starts again after an install of the same authority and in
// a new lifetime of A; the wall clock does not shorten it.
func TestPlacementPolicyWaitsInFullAfterARestart(t *testing.T) {
	for name, again := range map[string]func(*exchangeWorld){
		"install": func(e *exchangeWorld) { e.install() },
		"restart": func(e *exchangeWorld) {
			p, err := newPlacementCounters(e.nodes[roleA].r, &PlacementOptions{Clock: e.clock.Now})
			if err != nil {
				e.t.Fatal(err)
			}
			e.x[roleA] = newPlacementExchange(p, e.n.carriers[roleA])
			e.x[roleA].prove = proven
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := policyWorld(t, 22)
			if got := e.minutes(101, 120); !slices.Contains(got, policy.Proposed) {
				t.Fatalf("no proposal to begin with: %v", got)
			}
			again(e)
			e.tick() // bucket 120: the new start
			if s := e.x[roleA]; s.state.Round != 0 || len(e.rounds()) != 0 {
				t.Fatalf("kept %+v", s.state)
			}
			if name == "install" {
				e.n.open(roleA, roleB)
				e.n.open(roleA, roleC)
			}
			got := e.minutes(121, 136)
			if i := slices.Index(got, policy.Proposed); i != 135-121 {
				t.Fatalf("proposed at %d of %v", i, got)
			}
		})
	}
	t.Run("clock step", func(t *testing.T) {
		e := policyWorld(t, 23)
		e.minutes(101, 104)
		e.clock.step(time.Hour)
		got := e.minutes(165, 180) // bucket 165 is 5 minutes after the start
		if i := slices.Index(got, policy.Proposed); i != 175-165 {
			t.Fatalf("proposed at %d of %v", i, got)
		}
	})
}

// A round without every host starts confirmation again.
func TestPlacementPolicyIncompleteRoundResets(t *testing.T) {
	e := policyWorld(t, 24)
	e.minutes(101, 115)
	b := e.x[roleB]
	e.x[roleB] = nil // B misses window 115
	got := e.minutes(116, 116)
	e.x[roleB] = b
	got = append(got, e.minutes(117, 123)...)
	want := []policy.Reason{policy.Confirming, policy.Confirming, policy.Incomplete, policy.Confirming, policy.Confirming, policy.Proposed, policy.Confirming, policy.Confirming}
	if !slices.Equal(got, want) {
		t.Fatalf("decisions %v, want %v", got, want)
	}
}

// What nobody can show is false: as the daemon runs today no host is eligible,
// so A proposes nothing, and the operator reads why.
func TestPlacementPolicyUnprovenIsIneligible(t *testing.T) {
	e := allRoles(t, 25)
	for _, r := range e.minutes(101, 125) {
		if r != 0 && r != policy.Incomplete && r != policy.NoEligible {
			t.Fatalf("reason %v", r)
		}
	}
	v := e.x[roleA].view()
	d := v.Rounds[len(v.Rounds)-1].Decision
	if d.Action != "hold" || d.Reason != "no-eligible" || d.Target != "" || len(d.Ineligible) != 3 {
		t.Fatalf("decision %+v", d)
	}
	for _, h := range d.Ineligible {
		if h.Reason != "source readiness" {
			t.Fatalf("host %+v", h)
		}
	}
	if len(e.x[roleB].view().Rounds) != 0 {
		t.Fatal("a reporter decides")
	}
}

// The two facts the authority shows, and the closure's own readiness.
func TestPlacementPolicyFacts(t *testing.T) {
	e := policyWorld(t, 26)
	r, c := e.nodes[roleA].r, e.nodes[roleC].launch.Node
	reason := func() string {
		_, targets, ok := r.placementFacts(r.generation, proven)
		if !ok {
			t.Fatal("no facts")
		}
		return targets[c].Reason()
	}
	if got := reason(); got != "" {
		t.Fatalf("C: %q", got)
	}
	if _, _, ok := r.placementFacts(r.generation+1, proven); ok {
		t.Fatal("facts of another install")
	}
	was := r.authority.Volumes
	v := was[0]
	v.Volume, v.Replicas = record.UUID{0xff}, slices.DeleteFunc(slices.Clone(v.Replicas), func(n record.UUID) bool { return n == c })
	r.authority.Volumes = append(slices.Clone(was), v)
	if got := reason(); got != "not in every member's R" {
		t.Fatalf("C outside one R: %q", got)
	}
	v.Replicas = append(v.Replicas, record.UUID{0xee}) // in R, not in S
	r.authority.Volumes = []record.NormalVolume{v}
	if _, targets, _ := r.placementFacts(r.generation, proven); len(targets) != 2 {
		t.Fatalf("hosts outside S or R: %v", targets)
	}
	r.authority.Volumes = was
	// A new install does not know C's incarnation until it was reconciled.
	r.auth.Uninstall()
	if err := r.auth.Install(*r.authority); err != nil {
		t.Fatal(err)
	}
	if got := reason(); got != "not admitted normal" {
		t.Fatalf("C without an incarnation: %q", got)
	}
}

// While the closure is not ServingReady under the gate the policy holds.
func TestPlacementPolicyBlockedWhileNotServing(t *testing.T) {
	e := policyWorld(t, 27)
	e.minutes(101, 113)
	e.nodes[roleA].r.gate = NewReadinessGate()
	if got := e.minutes(114, 118); !slices.Equal(got, repeat(policy.Blocked, 5)) {
		t.Fatalf("decisions %v", got)
	}
}

// The operator reads the proposal, its target and the round it came from.
func TestPlacementPolicyView(t *testing.T) {
	e := policyWorld(t, 28)
	e.minutes(101, 115)
	v := e.x[roleA].view()
	d := v.Rounds[len(v.Rounds)-1].Decision
	if d == nil || d.Action != "propose" || d.Reason != "proposed" || d.Target != e.nodes[roleC].launch.Node.String() || d.Streak != 9 || // rounds 104 to 112
		len(d.Ineligible) != 0 {
		t.Fatalf("decision %+v", d)
	}
	raw, err := json.Marshal(d)
	if err != nil || !strings.Contains(string(raw), `"ineligible":[]`) || !strings.Contains(string(raw), `"constrained":[]`) {
		t.Fatalf("%s %v", raw, err)
	}
}

// The restart rule rests on this: a full tenure covers any cooldown an earlier
// lifetime left behind.
func TestPlacementPolicyTenureCoversCooldown(t *testing.T) {
	if d := policy.Defaults(); d.Tenure < d.Cooldown {
		t.Fatalf("%+v", d)
	}
}
