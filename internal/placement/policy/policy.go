// Package policy is the pure placement D9 decision rule of task SN15
// (docs/spec/Preferred-owner.md, "Decision rule and limits", and the SN14
// addendum). Decide performs no I/O and reads no clock: the caller passes one
// frozen collector round, the closure's installed placement hosts R with
// their eligibility, nondecreasing controller time and the previous State.
//
// The rule follows spec/tla/PreferredOwner.tla (Best, Advantage, Evaluate):
// the candidate is the host with the most requests among the eligible
// installed placement hosts; a tied maximum keeps the current owner. A
// candidate other than the owner, with at least 128 requests in the closure
// (summed over every host of S, outside-R origins included) and an advantage
// of at least 32 requests and 25% over the owner, extends a confirmation
// streak. Three successive complete rounds with the same candidate, 15
// minutes of owner tenure and 10 minutes of cooldown after the last attempt
// produce a proposal. An outside-R host is never a candidate; when it is the
// hottest requester the decision reports it as placement-constrained.
//
// Decided 2026-12-13 under the owner's delegation; the owner may override:
//   - "Successive" means consecutive collector round numbers and consecutive
//     window ends; a skipped round resets confirmation, like the
//     PlacementRound rule of the SN14 addendum.
//   - An eligibility change is a change of the eligible placement set between
//     rounds; it resets confirmation even when the candidate is unchanged.
//   - Tenure and cooldown delay a proposal without resetting confirmation;
//     the streak keeps growing and the move happens on the first round that
//     satisfies both (as in the TLA Evaluate action).
//   - A proposal resets the streak; the handoff controller, not this package,
//     changes the owner and records activation and attempt times.
//
// D9 only proposes. It never changes R or S, admits an outside-R host into R,
// moves data or acts on owner failure.
package policy

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Config holds the policy parameters.
type Config struct {
	MinSample      uint64        // minimum complete closure sample
	MinAdvance     uint64        // advantage in requests over the owner
	AdvancePercent uint64        // advantage in percent of the owner's count
	Confirmations  int           // successive complete rounds with the same winner
	Tenure         time.Duration // since the owner's activation
	Cooldown       time.Duration // after any completed or abandoned attempt
}

// Defaults returns the initial policy defaults of Preferred-owner.md.
func Defaults() Config {
	return Config{MinSample: 128, MinAdvance: 32, AdvancePercent: 25, Confirmations: 3, Tenure: 15 * time.Minute, Cooldown: 10 * time.Minute}
}

// ErrStale reports a replayed or old round, or controller time going
// backwards. The state is unchanged.
var ErrStale = errors.New("placement policy: stale round or time")

// ErrInput reports a malformed input.
var ErrInput = errors.New("placement policy: malformed input")

// HostCount is one host's unique request count in a round.
type HostCount struct {
	Node     record.UUID
	Requests uint64
}

// Round is one closed collector round. Complete means every host of S had
// exactly one clean summary for the window; Counts has one entry per host of S.
type Round struct {
	Round, Last uint64
	Complete    bool
	Counts      []HostCount
}

// Eligibility of one installed placement host as a target A'.
type Eligibility struct {
	InEveryR       bool // in every member volume's installed R
	AdmittedNormal bool // admitted normal origin
	SourceReady    bool // verified source/baseline readiness
	Barriers       bool // required platform barriers
	Compatible     bool // compatible incarnations and configuration
	Reserve        bool // can reserve projection, records, pins, queues, transition reserve
	Partner        bool // a distinct compatible B' in R with owner-origin retention reserve
}

// Reason names the first failing check, or "" when eligible.
func (e Eligibility) Reason() string {
	checks := []struct {
		ok   bool
		name string
	}{
		{e.InEveryR, "not in every member's R"}, {e.AdmittedNormal, "not admitted normal"},
		{e.SourceReady, "source readiness"}, {e.Barriers, "platform barriers"},
		{e.Compatible, "incompatible"}, {e.Reserve, "reserve"}, {e.Partner, "no partner"},
	}
	for _, c := range checks {
		if !c.ok {
			return c.name
		}
	}
	return ""
}

// Closure is the closure's installed state as the controller sees it.
type Closure struct {
	Authority     record.Hash    // installed authority hash
	Owner         record.UUID    // current A
	Activated     time.Duration  // controller time of A's activation
	AttemptEnded  *time.Duration // controller time of the last attempt's end, if any
	AttemptActive bool           // an attempt is in progress
	Blocked       string         // closure-level refusal: partial discovery, incompatible placement, pending reconfiguration, missing reserve, unknown continuity
}

// Input is one evaluation.
type Input struct {
	Now       time.Duration // nondecreasing, restart-safe controller time
	Closure   Closure
	Round     Round
	Placement []record.UUID // installed placement hosts R, each also in S
	Targets   map[record.UUID]Eligibility
}

// State carries confirmation between evaluations.
type State struct {
	Round, Last uint64
	Now         time.Duration
	Authority   record.Hash
	Pool        string // canonical eligible set
	Winner      record.UUID
	Streak      int
	Confirming  [3]Round // newest last; valid entries are the last min(Streak,3)
}

// Action is the decision.
type Action uint8

const (
	Hold    Action = iota + 1
	Propose        // start a cooperative transition to Target
)

// Reason explains a decision.
type Reason uint8

const (
	Incomplete Reason = iota + 1
	Blocked
	AttemptActive
	InsufficientSample
	NoEligible
	Tie
	OwnerHottest
	InsufficientAdvantage
	Confirming
	Tenure
	Cooldown
	Proposed
)

func (a Action) String() string {
	return name([]string{"hold", "propose"}, int(a))
}

func (r Reason) String() string {
	return name([]string{"incomplete", "blocked", "attempt-active", "insufficient-sample", "no-eligible", "tie", "owner-hottest",
		"insufficient-advantage", "confirming", "tenure", "cooldown", "proposed"}, int(r))
}

// name returns the name of the 1-based value v.
func name(names []string, v int) string {
	if v < 1 || v > len(names) {
		return "unknown"
	}
	return names[v-1]
}

// Decision is the outcome of one evaluation.
type Decision struct {
	Action      Action
	Reason      Reason
	Target      record.UUID
	Streak      int
	Rounds      []Round     // the confirming rounds of a proposal, oldest first
	Constrained []HostCount // outside-R hosts hotter than every R host (report only)
	Ineligible  []HostCount // R hosts hotter than the candidate but ineligible
}

// Decide evaluates one frozen round once. A stale round or time returns
// ErrStale and the unchanged state.
func Decide(cfg Config, st State, in Input) (Decision, State, error) {
	counts, err := checkInput(in)
	if err != nil {
		return Decision{}, st, err
	}
	if in.Round.Round <= st.Round || in.Round.Last <= st.Last || in.Now < st.Now {
		return Decision{}, st, fmt.Errorf("%w: round %d/%d at %v after %d/%d at %v", ErrStale, in.Round.Round, in.Round.Last, in.Now, st.Round, st.Last, st.Now)
	}
	pool := eligible(in)
	poolKey := key(pool)
	keep := st.Round != 0 && in.Round.Round == st.Round+1 && in.Round.Last == st.Last+1 &&
		in.Closure.Authority == st.Authority && poolKey == st.Pool
	next := State{Round: in.Round.Round, Last: in.Round.Last, Now: in.Now, Authority: in.Closure.Authority, Pool: poolKey}
	d := Decision{Action: Hold}
	d.Constrained, d.Ineligible = reports(in, counts, pool)
	reason, candidate := evaluate(cfg, in, counts, pool)
	if reason != 0 {
		d.Reason = reason
		return d, next, nil
	}
	next.Winner, next.Streak = candidate, 1
	if keep && st.Winner == candidate {
		next.Streak = st.Streak + 1
		next.Confirming = st.Confirming
	}
	copy(next.Confirming[:], next.Confirming[1:])
	next.Confirming[2] = in.Round
	d.Target, d.Streak = candidate, next.Streak
	switch {
	case next.Streak < cfg.Confirmations:
		d.Reason = Confirming
	case in.Now-in.Closure.Activated < cfg.Tenure:
		d.Reason = Tenure
	case in.Closure.AttemptEnded != nil && in.Now-*in.Closure.AttemptEnded < cfg.Cooldown:
		d.Reason = Cooldown
	default:
		d.Action, d.Reason = Propose, Proposed
		d.Rounds = append([]Round(nil), next.Confirming[:]...)
		next.Winner, next.Streak, next.Confirming = record.UUID{}, 0, [3]Round{}
	}
	return d, next, nil
}

// evaluate returns a resetting reason, or the candidate with enough samples
// and advantage.
func evaluate(cfg Config, in Input, counts map[record.UUID]uint64, pool []record.UUID) (Reason, record.UUID) {
	switch {
	case !in.Round.Complete:
		return Incomplete, record.UUID{}
	case in.Closure.Blocked != "":
		return Blocked, record.UUID{}
	case in.Closure.AttemptActive:
		return AttemptActive, record.UUID{}
	}
	var total uint64
	for _, n := range counts {
		total += n
	}
	if total < cfg.MinSample {
		return InsufficientSample, record.UUID{}
	}
	if len(pool) == 0 {
		return NoEligible, record.UUID{}
	}
	best, tied := pool[0], false
	for _, n := range pool[1:] {
		switch {
		case counts[n] > counts[best]:
			best, tied = n, false
		case counts[n] == counts[best]:
			tied = true
		}
	}
	owner := in.Closure.Owner
	switch {
	case tied:
		return Tie, record.UUID{}
	case best == owner:
		return OwnerHottest, record.UUID{}
	}
	b, o := counts[best], counts[owner]
	if b < o+cfg.MinAdvance || 100*b < (100+cfg.AdvancePercent)*o {
		return InsufficientAdvantage, record.UUID{}
	}
	return 0, best
}

func checkInput(in Input) (map[record.UUID]uint64, error) {
	r := in.Round
	if r.Round == 0 || r.Last < 5 {
		return nil, fmt.Errorf("%w: round %d window end %d", ErrInput, r.Round, r.Last)
	}
	if in.Now < in.Closure.Activated || (in.Closure.AttemptEnded != nil && in.Now < *in.Closure.AttemptEnded) {
		return nil, fmt.Errorf("%w: controller time before activation or attempt end", ErrInput)
	}
	counts := map[record.UUID]uint64{}
	for _, c := range r.Counts {
		if _, dup := counts[c.Node]; dup || c.Node == (record.UUID{}) {
			return nil, fmt.Errorf("%w: duplicate or zero host", ErrInput)
		}
		counts[c.Node] = c.Requests
	}
	if _, ok := counts[in.Closure.Owner]; !ok {
		return nil, fmt.Errorf("%w: owner has no count", ErrInput)
	}
	seen := map[record.UUID]bool{}
	for _, n := range in.Placement {
		if _, ok := counts[n]; !ok || seen[n] {
			return nil, fmt.Errorf("%w: placement host outside S or repeated", ErrInput)
		}
		seen[n] = true
	}
	return counts, nil
}

// eligible returns the eligible placement hosts, sorted.
func eligible(in Input) []record.UUID {
	var pool []record.UUID
	for _, n := range in.Placement {
		if e, ok := in.Targets[n]; ok && e.Reason() == "" {
			pool = append(pool, n)
		}
	}
	sort.Slice(pool, func(i, j int) bool { return bytes.Compare(pool[i][:], pool[j][:]) < 0 })
	return pool
}

func key(pool []record.UUID) string {
	var b []byte
	for _, n := range pool {
		b = append(b, n[:]...)
	}
	return string(b)
}

// reports lists outside-R hosts hotter than every R host, and ineligible R
// hosts hotter than every eligible one.
func reports(in Input, counts map[record.UUID]uint64, pool []record.UUID) (constrained, ineligible []HostCount) {
	inR, ok := map[record.UUID]bool{}, map[record.UUID]bool{}
	var maxR, maxPool uint64
	for _, n := range in.Placement {
		inR[n] = true
		maxR = max(maxR, counts[n])
	}
	for _, n := range pool {
		ok[n] = true
		maxPool = max(maxPool, counts[n])
	}
	for _, c := range in.Round.Counts {
		switch {
		case !inR[c.Node] && c.Requests > maxR:
			constrained = append(constrained, c)
		case inR[c.Node] && !ok[c.Node] && c.Requests > maxPool:
			ineligible = append(ineligible, c)
		}
	}
	return constrained, ineligible
}
