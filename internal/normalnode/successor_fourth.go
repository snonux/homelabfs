package normalnode

// The fourth node behind a takeover (docs/design/Fourth-node.md, slice 3c). It is admitted and keeps no copy. Each takeover excludes it, and it
// can be of no pair, so by the rule of successor_replica.go it would serve nobody any more. But it holds nothing that anybody else lacks:
// what its earlier launches wrote under the authority before is decided, and no launch wrote under the present one. So the first launch of it
// that joins under a successor serves, from an empty journal. What that rests on:
//
//   - Two launches would write the same journal. So a launch serves only if the sequencer of the authority has its join record and knows of no other
//     launch of its node under it (isFirst). Each launch that serves was there before, and no record ever goes: so the next one hears of it. The
//     sequencer has no second disk and no second launch under one authority, and without it nobody serves.
//   - The sequencer takes requests of the first launch that says so, and of no other one (claimLocked).
//
// The next takeover finds the join record as it finds that of every launch, and what the launch wrote at B or C (second_disk.go).

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

var (
	errNoBaseYet = errors.New("normalnode: this node keeps no copy of the volume, and serves only with the base of the authority (takeover-base)")
	errFirst     = errors.New("normalnode: the sequencer does not say whether another launch of this node joined under this authority")
)

// servesWithoutCopy says whether this launch may have the rights of a node without a copy under the successor a.
func (n *Node) servesWithoutCopy(ctx context.Context, a record.NormalAuthority, hash record.Hash) (bool, error) {
	f, roles := n.takeover.fence, n.repl.roles
	if f == nil || roles == nil || n.journal == nil || !slices.Contains(survey.NoCopy(a), n.repl.local.Node) {
		return false, nil
	}
	shared, ok := roles.cfg.Journals.(interface{ Shared() *SharedJournals })
	if !ok || roles.cfg.runs != nil {
		return false, nil
	}
	if first, err := f.isFirst(ctx, a, hash); err != nil || !first {
		return false, err
	}
	if had, err := n.hasOwnFrame(ctx, a, shared.Shared().limits); err != nil || had { // then the sequencer forgot a launch that it should know
		return false, err
	}
	if k := roles.succeeds(hash); k == nil || k.view == nil { // the root of the volume and the earlier answers are in it
		return false, errNoBaseYet
	}
	return true, nil
}

// servesInstalled is the end of the install of such a launch: what the formation says of a first authority, and V1 of the pair.
func (n *Node) servesInstalled(a record.NormalAuthority, hash record.Hash) error {
	_, now, generation, ok := n.repl.installedAt()
	if !ok || now != hash {
		return ErrStaleAuthority
	}
	if n.readiness == nil {
		return nil
	}
	return n.repl.ReportReadinessAt(generation, hash, recovery.Status{Closure: a.Closure, Phase: recovery.Serving})
}

// leavesJournal says that this node keeps no copy and has no right under the installed successor. It writes no frame then, also not the first one of
// a journal: another launch of it has that journal, or had.
func (r *Replication) leavesJournal(a record.NormalAuthority, hash record.Hash) bool {
	return r.onlyCopies(hash) && slices.Contains(survey.NoCopy(a), r.local.Node)
}

// claimLocked notes at A that l, the first launch of a node without a copy that says so, has a right again. Such a launch says that it looked at its
// disk (EarlierDataChecked), and one without a right never does. It holds as long as the authority is installed here. A has no second launch under
// it, so nobody forgets it.
func (r *Replication) claimLocked(l record.Launch) {
	if r.authority == nil || r.local != r.authority.Sequencer || !r.roles.succeeds(r.hash).without(l.Node) || !slices.Contains(survey.NoCopy(*r.authority), l.Node) {
		return
	}
	if _, ok := r.claims[l.Node]; ok {
		return
	}
	if r.claims == nil {
		r.claims = map[record.UUID]record.Launch{}
	}
	r.claims[l.Node] = l
}

// claimed says whether A takes requests of l although a takeover gave its node up.
func (r *Replication) claimed(l record.Launch) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	has, ok := r.claims[l.Node]
	return ok && has == l
}

// isFirst says whether the sequencer of a has the join record of this launch under by and no other one of its node. Both answers are for good.
func (f *fenceSide) isFirst(ctx context.Context, a record.NormalAuthority, by record.Hash) (bool, error) {
	f.mu.Lock()
	first, known := f.first[by]
	f.mu.Unlock()
	if known {
		return first, nil
	}
	first, err := f.knowsNoOther(ctx, a, by)
	if err != nil {
		return false, fmt.Errorf("%w: node %v: %w", errFirst, a.Sequencer.Node, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.first[by] = first
	return first, nil
}

// knowsNoOther brings the record to the sequencer, which can have missed it until now, and asks for all that it has behind that.
func (f *fenceSide) knowsNoOther(ctx context.Context, a record.NormalAuthority, by record.Hash) (bool, error) {
	raw, err := participant.EncodeJoin(f.cluster, f.record(by))
	if err != nil {
		return false, err
	}
	ctx, end := context.WithTimeout(ctx, f.askTime)
	defer end()
	asks := func(ask record.FenceAsk) ([]byte, error) {
		return f.asks(ctx, f.route, a.Sequencer.Node, by, a.Closure, ask)
	}
	if _, err := asks(record.FenceAsk{What: record.FenceJoin, Bytes: raw}); err != nil {
		return false, err
	}
	all, err := asks(record.FenceAsk{What: record.FenceJoins})
	if err != nil {
		return false, err
	}
	joins, err := participant.DecodeJoins(f.cluster, by, all)
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(joins, func(j participant.Join) bool { return j.Daemon == f.self }) {
		return false, errors.New("it does not have the record that it took")
	}
	return !slices.ContainsFunc(joins, func(j participant.Join) bool { return j.Daemon.Node == f.self.Node && j.Daemon != f.self }), nil
}
