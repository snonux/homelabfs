package promotion

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Hold reasons of Choose.
const (
	ReasonPair       = "pair-unavailable"        // no eligible A'
	ReasonPartner    = "partner-unavailable"     // A' found, no distinct eligible B'
	ReasonPreference = "preference-refused"      // the preferred A' is unknown or ineligible
	ReasonSequencer  = "sequencer-discontinuous" // PARTNER: the continuous A did not answer in its launch
)

// Member is one closure member volume and its installed placement R.
type Member struct {
	Volume   record.UUID
	Replicas []record.UUID
}

// Candidate is one node's verified status answer for the pair choice. The
// flags are facts the controller verified (launch, admission, readiness,
// lineage, reservation); Coverage is the node's longest verified durable
// coverage of the predecessor's selected cut per member volume, counted in
// selected serials, never local stream positions.
type Candidate struct {
	Launch                                              record.Launch
	Admitted, Alive, Ready, Verified, Lineage, Reserved bool
	// Returning marks a former A or B back in a recovery-only launch;
	// Classified that its per-frame classification is complete.
	Returning, Classified bool
	// RAMIntact marks the former B whose RAM continuity is intact.
	RAMIntact bool
	Coverage  map[record.UUID]uint64
}

// PairInput is the pair choice of one attempt. Replaced is the node whose
// loss caused the transition (zero for COLD), FormerA and FormerB the
// predecessor's A and B nodes. Preferred is the explicit A' preference of the
// allocation request (test-only until an admin command exists). Sequencer
// set selects the PARTNER profile: A' is that continuous launch and Revoked
// lists the replaced B launches.
type PairInput struct {
	Members          []Member
	Candidates       []Candidate
	Replaced         record.UUID
	FormerA, FormerB record.UUID
	Preferred        *record.UUID
	Sequencer        *record.Launch
	Revoked          []record.Launch
}

// Pair is Choose's answer: a distinct A' and B', or a hold with a reason.
type Pair struct {
	A, B   record.Launch
	Hold   transition.Hold
	Reason string
}

// Ready reports whether a pair was chosen.
func (p Pair) Ready() bool { return p.Hold == transition.Running && p.A != (record.Launch{}) }

// Candidates is the M1 ranking for transition.MaterializeConfig: exactly
// A' then B', so M1 cannot substitute another node; nil without a pair.
func (p Pair) Candidates() []record.UUID {
	if !p.Ready() {
		return nil
	}
	return []record.UUID{p.A.Node, p.B.Node}
}

// Choose applies the RC03 pair rules (Takeover.md, "Choosing the
// prospective pair (A', B')").
func Choose(in PairInput) Pair {
	pool := eligible(in)
	if in.Sequencer != nil {
		return choosePartner(in, pool)
	}
	var a Candidate
	switch {
	case in.Preferred != nil:
		i := slices.IndexFunc(pool, func(c Candidate) bool { return c.Launch.Node == *in.Preferred && canBeA(in, c) })
		if i < 0 {
			return Pair{Hold: transition.NeedsOperator, Reason: ReasonPreference}
		}
		a = pool[i]
	default:
		ranked := rank(in, pool)
		i := slices.IndexFunc(ranked, func(c Candidate) bool { return canBeA(in, c) })
		if i < 0 {
			return Pair{Hold: transition.Waiting, Reason: ReasonPair}
		}
		a = ranked[i]
	}
	return withB(in, pool, a.Launch)
}

// choosePartner keeps the continuous A and ranks B' only.
func choosePartner(in PairInput, pool []Candidate) Pair {
	if !slices.ContainsFunc(pool, func(c Candidate) bool { return c.Launch == *in.Sequencer }) {
		return Pair{Hold: transition.NeedsOperator, Reason: ReasonSequencer}
	}
	return withB(in, pool, *in.Sequencer)
}

// withB picks the best-ranked eligible node other than A'.
func withB(in PairInput, pool []Candidate, a record.Launch) Pair {
	for _, c := range rank(in, pool) {
		if c.Launch.Node != a.Node {
			return Pair{A: a, B: c.Launch}
		}
	}
	return Pair{Hold: transition.Waiting, Reason: ReasonPartner}
}

// eligible is the eligible set for either role: one answer per node, in R
// of every member, admitted, Alive and RecoveryReady in a verified launch,
// compatible lineage, reservation held, not a revoked launch, and classified
// when returning.
func eligible(in PairInput) []Candidate {
	count := map[record.UUID]int{}
	for _, c := range in.Candidates {
		count[c.Launch.Node]++
	}
	var out []Candidate
	for _, c := range in.Candidates {
		switch {
		case count[c.Launch.Node] != 1, !c.Launch.Node.Valid(), !c.Launch.Incarnation.Valid(),
			!c.Admitted, !c.Alive, !c.Ready, !c.Verified, !c.Lineage, !c.Reserved,
			c.Returning && !c.Classified, slices.Contains(in.Revoked, c.Launch), !inEveryR(in.Members, c.Launch.Node):
			continue
		}
		out = append(out, c)
	}
	return out
}

func inEveryR(ms []Member, node record.UUID) bool {
	if len(ms) == 0 {
		return false
	}
	for _, m := range ms {
		if !slices.Contains(m.Replicas, node) {
			return false
		}
	}
	return true
}

// canBeA excludes the replaced node and a returning former A (B' only).
func canBeA(in PairInput, c Candidate) bool {
	if in.Replaced.Valid() && c.Launch.Node == in.Replaced {
		return false
	}
	return !in.FormerA.Valid() || c.Launch.Node != in.FormerA
}

// rank orders the pool: the former B with intact RAM first, then the longest
// coverage per member volume in volume UUID order, then the smallest node.
func rank(in PairInput, pool []Candidate) []Candidate {
	vols := make([]record.UUID, 0, len(in.Members))
	for _, m := range in.Members {
		vols = append(vols, m.Volume)
	}
	slices.SortFunc(vols, func(x, y record.UUID) int { return bytes.Compare(x[:], y[:]) })
	formerB := func(c Candidate) bool { return in.FormerB.Valid() && c.Launch.Node == in.FormerB && c.RAMIntact }
	out := slices.Clone(pool)
	slices.SortStableFunc(out, func(x, y Candidate) int {
		if fx, fy := formerB(x), formerB(y); fx != fy {
			if fx {
				return -1
			}
			return 1
		}
		for _, v := range vols {
			if cx, cy := x.Coverage[v], y.Coverage[v]; cx != cy {
				if cx > cy {
					return -1
				}
				return 1
			}
		}
		return bytes.Compare(x.Launch.Node[:], y.Launch.Node[:])
	})
	return out
}
