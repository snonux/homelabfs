package origintxn

import (
	"cmp"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// OwnWrite is one chosen ordinary write of A's own as the recovery read it: by its choice
// and by nothing else. Result is O's word of what a COMMIT did; nil if none is durable, and
// then the successor computes the effect again from the grant, under the same Operation.
type OwnWrite struct {
	Authority record.Hash
	Serial    uint64
	Grant     record.NormalRef
	Operation record.UUID
	Commit    bool
	Result    *record.NormalRef
	// Value is what the grant says that the caller is told: of its result, or of a DECLINE.
	Value record.GrantResult
	// Volume and Mutation are the grant's: the redo of a COMMIT, as A's view applied it.
	Volume   record.UUID
	Mutation record.Mutation
	// Origin is the launch that wrote: A's for an own write.
	Origin record.Launch

	at place
}

// place is where a slot stands in the closure's order: its authority, counted from the
// first one of the recovery, and its serial under it.
type place struct {
	chain  int
	serial uint64
}

func (p place) before(q place) bool {
	return p.chain < q.chain || p.chain == q.chain && p.serial < q.serial
}

// Effect is one change of the successor's starting view: a terminal COMMITTED transaction,
// a chosen COMMIT of an own write of A, or a chosen COMMIT of an ordinary write of another
// origin (part 10 of the transactions, item 3). Exactly one of the three is set.
type Effect struct {
	Transaction *RecoveredTransaction
	Own         *OwnWrite
	Other       *OwnWrite
}

// PlannedAt is the authority, as an index into RecoverInput.Predecessors, whose A planned the
// change: the one that granted an ordinary write, and the one of a transaction's first bind.
// A successor that finishes a COMMIT of before publishes the plan that it read, and no plan
// of its own. It says nothing of a transaction that a checkpoint left open below a start.
func (e Effect) PlannedAt() int {
	if w := cmp.Or(e.Own, e.Other); w != nil {
		return w.at.chain
	}
	return e.Transaction.planned
}

// Effects lists what Visible and the COMMITs of OwnWrites and OthersWrites have, in the one
// order of the closure: a write of another origin joins by its place, with nothing else
// changed. A run holds the closure until it ends, so a transaction stands as a whole where
// its result does. Applied in this order over the first baseline they are the successor's
// starting view.
func (r *Recovered) Effects() []Effect {
	type placed struct {
		Effect
		at place
	}
	var all []placed
	for _, t := range r.Visible() {
		all = append(all, placed{Effect{Transaction: &t}, t.at})
	}
	for _, w := range r.OwnWrites() {
		if w.Commit {
			all = append(all, placed{Effect{Own: &w}, w.at})
		}
	}
	for _, w := range r.OthersWrites() {
		if w.Commit {
			all = append(all, placed{Effect{Other: &w}, w.at})
		}
	}
	slices.SortStableFunc(all, func(a, b placed) int {
		switch {
		case a.at.before(b.at):
			return -1
		case b.at.before(a.at):
			return 1
		}
		return 0
	})
	out := make([]Effect, len(all))
	for i, e := range all {
		out[i] = e.Effect
	}
	return out
}
