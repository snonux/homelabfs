package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
)

// Each node that may lead a recovery proves the checkpoints of the authority that runs for itself.
// For that it needs what the authority began from, and only the node that led the takeover has
// read it (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 11). So A makes it
// durable before it serves, and there is one set of it for each authority.

// takeovers are the stores of all nodes that keep it, as keepstore.Takeovers has one of them.
type takeovers interface {
	// Load returns what successor began from, if any store has it. A store that cannot be read is
	// an error and not an empty one.
	Load(ctx context.Context, successor record.Hash) (origintxn.Takeover, bool, error)
	// Keep makes it durable on B's disk and then on A's, before it returns. The same one again is
	// no error.
	Keep(context.Context, origintxn.Takeover) error
}

// takenOver is the evidence that a recovery for a has kept already. Every later try for a, and B,
// begins from that, at the same start, and not from what is read now: the copies of the first try are among the
// evidence by now, so it would be another set, and no second one may be kept.
func (s *roleState) takenOver(ctx context.Context, a record.NormalAuthority, e runEvidence, baseline record.Hash) (in origintxn.RecoverInput, begun []storage.Snapshot, highest map[record.Hash]uint64, ok bool, err error) {
	if e.Takeovers == nil {
		return in, nil, nil, false, nil
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return in, nil, nil, false, err
	}
	t, ok, err := e.Takeovers.Load(ctx, hash)
	if err != nil || !ok {
		return in, nil, nil, false, differs(err)
	}
	before, of, err := t.Lineage()
	if err != nil {
		return in, nil, nil, false, err
	}
	want, _, err := origintxn.Takeover{Predecessors: e.Predecessors, Successor: a}.Lineage()
	if err != nil {
		return in, nil, nil, false, err
	}
	if of != hash || !slices.Equal(before, want) || t.Start == (record.Hash{}) && t.Baseline != baseline {
		return in, nil, nil, false, fmt.Errorf("normalnode: the evidence that is kept of this takeover is of other authorities or of another first baseline: %w", fsapi.Stale)
	}
	var start *origintxn.Start
	if t.Start != (record.Hash{}) { // that one, though the nodes may have agreed on a later one since
		if start, begun, err = e.beginAt(ctx, t.Start); err != nil {
			return in, nil, nil, false, err
		}
	}
	if in, err = t.Evidence(start); err != nil {
		return in, nil, nil, false, err
	}
	in.OwnWrites, in.OthersWrites = s.cfg.runs.ownWrites, s.cfg.runs.othersWrites
	highest, err = serialsOf(in)
	return in, begun, highest, err == nil, err
}

// serialsOf is what runInput finds as highest while it reads the disks.
func serialsOf(in origintxn.RecoverInput) (map[record.Hash]uint64, error) {
	highest := map[record.Hash]uint64{}
	all := make([][][]byte, 0, len(in.Journals)+len(in.Equivalents))
	for _, j := range in.Journals {
		all = append(all, j.Frames)
	}
	for _, e := range in.Equivalents {
		all = append(all, e.Frames)
	}
	for _, frames := range all {
		for _, raw := range frames {
			if err := raise(highest, raw); err != nil {
				return nil, err
			}
		}
	}
	raiseTo(highest, in.Start)
	for _, w := range in.Witnesses {
		highest[w.Authority] = max(highest[w.Authority], w.Disk.Selected)
	}
	return highest, nil
}

// handOn keeps what a recovery began from, once it was right. A set that was kept before is kept
// again: the first try may have reached only one of the disks.
func handOn(ctx context.Context, to takeovers, in origintxn.RecoverInput) error {
	t, err := origintxn.TakeoverOf(in)
	if err != nil {
		return err
	}
	if err := to.Keep(ctx, t); err != nil {
		return fmt.Errorf("keep what this authority began from: %w", notKept(err))
	}
	return nil
}

// errNotKept marks a refusal while a recovery kept what it rests on: a part of that can be on the
// disks, though no authority was installed.
var errNotKept = errors.New("the recovery evidence is not kept whole")

func notKept(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errNotKept, differs(err))
}

// differs gives a store's word that the evidence is not of what it has the class of a contradiction.
func differs(err error) error {
	if errors.Is(err, keepstore.ErrDiffer) {
		return fmt.Errorf("%w: %w", err, fsapi.Stale)
	}
	return err
}

// endedFirst asks whether the authorities before have ended on this node before anything is kept:
// a later try takes what is kept for the whole history (Replication.mayKeep).
type endedFirst struct {
	takeovers
	ended func() error
}

func (e endedFirst) Keep(ctx context.Context, t origintxn.Takeover) error {
	if err := e.ended(); err != nil {
		return err
	}
	return e.takeovers.Keep(ctx, t)
}
