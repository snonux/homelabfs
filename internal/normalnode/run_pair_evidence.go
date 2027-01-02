package normalnode

import (
	"bytes"
	"fmt"
	"math"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// What a successor with transactions begins from, as each node of a takeover makes it from its own disk (r15 slice 7b;
// docs/spec/Transactions/16-the-takeover-of-a-daemon.md, items 4 to 6). Either the disk of A is not among it, or A stays and that of B or of the third
// node is not (docs/spec/Takeover/23-a-new-partner.md, "With transactions", and 25-a-third-node-given-up.md).

// errNoKept: the evidence stands on what B kept in memory, and no other word about A's own work is taken in its place.
var errNoKept = fmt.Errorf("WAITING(own-writes): the journals of the two nodes do not have the whole set of what B kept in memory of A's own work: %w", fsapi.Unavailable)

// pairEvidence is the evidence that next, the successor of old, begins from. b is the survey of both nodes, which both have the
// same (survey.Pair), so both make the same here. before is what old itself began from, nil if it is the first authority; then
// baseline is the hash of the volume before slot 1. With an agreed start of old (b.Start) it begins there, and neither counts.
//
// The cut ends of the journals are those of the two reports: each journal ends before its own, and the recovery holds that
// against what both disks say of it. No other one is looked for (item 5).
func pairEvidence(old, next record.NormalAuthority, b survey.Both, before *origintxn.Takeover, baseline record.Hash) (none origintxn.Takeover, err error) {
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		return none, err
	}
	out := origintxn.Takeover{Baseline: baseline}
	if before != nil {
		_, of, err := before.Lineage()
		if err != nil {
			return none, err
		}
		if of != hash || baseline != (record.Hash{}) {
			return none, fmt.Errorf("normalnode: the evidence of the takeover before is of authority %x, and not of %x: %w", of[:4], hash[:4], fsapi.Stale)
		}
		out = *before
	}
	if s := b.Start; s != nil { // what the authority itself began from is in it, and every journal below its cuts
		out = origintxn.Takeover{Start: s.Digest, Predecessors: out.Predecessors, Gone: out.Gone}
	}
	if len(b.Disks) != 2 || len(b.Reports) != 2 {
		return none, fmt.Errorf("normalnode: the survey of %d nodes: %w", len(b.Disks), fsapi.Invalid)
	}
	journals := b.Disks[0].Journals // the same in both
	for _, j := range journals {
		if b.Start != nil {
			break // survey.Pair held each one against the cut of the start
		}
		if err := fromItsStart(old, j); err != nil {
			return none, err
		}
	}
	copied := origintxn.Equivalent{Authority: hash}
	lost, beside := b.Basis.GaveUpBeside(old)
	if beside {
		copied.Holder, copied.Missing, copied.Frames = old.Sequencer, lost, copiesOf(old, lost, journals)
	} else {
		kept, whole, err := survey.OwnWork(old, journals)
		switch {
		case err != nil:
			return none, err
		case !whole || b.Basis.Own != selection.OwnKept:
			return none, errNoKept
		}
		copied.Holder, copied.Missing = old.OwnerPartner, old.Sequencer.Node
		if copied.Frames, err = withCopies(kept, old, journals); err != nil {
			return none, err
		}
	}
	out.Successor, out.Predecessors = next, append(slices.Clone(out.Predecessors), old)
	out.Journals, out.Equivalents, out.Witnesses = slices.Clone(out.Journals), slices.Clone(out.Equivalents), slices.Clone(out.Witnesses)
	for i, d := range b.Disks {
		own := origintxn.Journal{Node: d.Reporter.Node}
		for _, j := range journals {
			if j.Stream.Origin == own.Node && under(old, j.Stream) {
				own.Frames = append(own.Frames, j.Frames...) // without the reports that are kept by their name alone: no slot is in one
			}
		}
		if at := slices.IndexFunc(out.Journals, func(j origintxn.Journal) bool { return j.Node == own.Node }); at >= 0 {
			own.Frames = slices.Concat(out.Journals[at].Frames, own.Frames)
			out.Journals[at] = own
		} else {
			out.Journals = append(out.Journals, own)
		}
		out.Witnesses = append(out.Witnesses, origintxn.Witness{Authority: hash, Disk: eachOnce(b.Reports[i].Disk)})
	}
	out.Equivalents = append(out.Equivalents, copied)
	out.Gone = slices.Clone(out.Gone)
	for _, l := range b.Attempt(old, record.TransitionPromise{}).Excluded {
		if !slices.Contains(out.Gone, l) {
			out.Gone = append(out.Gone, l)
		}
	}
	switch {
	case !beside:
		out.Lost = append(slices.Clone(out.Lost), hash)
	case lost == old.OwnerPartner.Node:
		out.LostPartners = append(slices.Clone(out.LostPartners), hash)
	default:
		out.LostThirds = append(slices.Clone(out.LostThirds), hash)
	}
	return out, out.Check()
}

// copiesOf are the frames of node under a as the copies at both nodes have them.
func copiesOf(a record.NormalAuthority, node record.UUID, journals []survey.Journal) (frames [][]byte) {
	for _, j := range journals {
		if j.Stream.Origin == node && under(a, j.Stream) {
			frames = append(frames, j.Frames...)
		}
	}
	return frames
}

// eachOnce is d with each statement one time: every frame that names another one makes the same one again, and all of them would take more
// room than the frames. The plan counts on it (planRuns.more).
func eachOnce(d selection.Disk) selection.Disk {
	type said struct {
		stream  record.OriginStream
		through uint64
		frame   record.NormalRef // zero for none
	}
	has, all := map[said]bool{}, d.Statements
	d.Statements = nil
	for _, s := range all {
		k := said{stream: s.Stream, through: s.Through}
		if s.Frame != nil {
			k.frame = *s.Frame
		}
		if !has[k] {
			has[k] = true
			d.Statements = append(d.Statements, s)
		}
	}
	return d
}

// fromItsStart refuses a journal that was trimmed where no node names a start: nothing says what is gone.
func fromItsStart(old record.NormalAuthority, j survey.Journal) error {
	if !under(old, j.Stream) || len(j.Frames)+len(j.Left) == 0 {
		return nil
	}
	first := uint64(math.MaxUint64)
	if len(j.Left) > 0 {
		first = j.Left[0].Ref.Sequence
	}
	if len(j.Frames) > 0 {
		ref, err := record.NormalReference(j.Frames[0])
		if err != nil {
			return err
		}
		first = min(first, ref.Sequence)
	}
	if first != 1 {
		return fmt.Errorf("normalnode: journal %s of node %s begins at frame %d, and neither node knows of an agreed start: %w", j.Stream.Journal, j.Stream.Origin, first, fsapi.Unsupported)
	}
	return nil
}

// withCopies are the frames of kept and, behind them, all others that the copies of A's journals have. A choice in one was on A's
// disk before it was sent, so it counts as one that is read there. Its grants are what is left of the ledger.
func withCopies(kept [][]byte, a record.NormalAuthority, journals []survey.Journal) ([][]byte, error) {
	frames, has := slices.Clone(kept), map[record.NormalRef]bool{}
	for _, raw := range kept {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, err
		}
		has[ref] = true
	}
	for _, j := range journals {
		if j.Stream.Origin != a.Sequencer.Node || !under(a, j.Stream) {
			continue
		}
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, err
			}
			if !has[ref] {
				frames = append(frames, bytes.Clone(raw))
			}
		}
	}
	return frames, nil
}
