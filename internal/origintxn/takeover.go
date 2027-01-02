package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Takeover is the evidence that one recovery began from, for one successor
// (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 11). Only the node that led the
// takeover has read it. Every node that is to prove a checkpoint of the successor needs the very
// same set: another one can have the same history and still another checkpoint, since a grant that
// nobody chose is in the highest serials and in Alive. keepstore.Takeovers keeps it.
//
// It is what the leading node read, not what is true of the disks: who takes it over trusts that
// node for that. Everything else is proven from it again, by each node for itself.
type Takeover struct {
	Successor    record.NormalAuthority
	Predecessors []record.NormalAuthority // all, oldest first, as in RecoverInput
	Baseline     record.Hash
	// Start is the digest of the start that the recovery began at, zero for the first baseline.
	// The start itself is no part of this: each node has it from its own proof.
	Start       record.Hash
	Journals    []Journal
	Equivalents []Equivalent
	Gone        []record.Launch
	Witnesses   []Witness
	Lost        []record.Hash
	// LostPartners has its own place in the bytes that keepstore writes, and only if it has an entry.
	LostPartners []record.Hash
	// LostThirds too, and it came later.
	LostThirds []record.Hash
}

// TakeoverOf is the evidence in in. It is worth handing on only once a Recover from in was right.
// What only checks a checkpoint on the way is refused: it is no evidence of the takeover. So is
// what the successor wrote already, which each node has from its own disk.
func TakeoverOf(in RecoverInput) (Takeover, error) {
	if in.Checkpoint != nil || in.Archives != nil || in.ArchiveThrough != nil || in.ReplayArchive {
		return Takeover{}, fmt.Errorf("%w: a checkpoint or its archives in the evidence of a takeover", ErrUnsupported)
	}
	t := Takeover{Successor: in.Successor, Predecessors: in.Predecessors, Baseline: in.Baseline,
		Journals: in.Journals, Equivalents: in.Equivalents, Gone: in.Gone, Witnesses: in.Witnesses, Lost: in.Lost, LostPartners: in.LostPartners, LostThirds: in.LostThirds}
	if in.Start != nil {
		t.Start, t.Baseline = in.Start.Digest, record.Hash{} // the start has the history's hash
	}
	return t, t.Check()
}

// Check refuses what cannot be the evidence of one takeover. It proves nothing of the history.
func (t Takeover) Check() error {
	lineage, successor, err := t.Lineage()
	if err != nil {
		return err
	}
	if len(lineage) == 0 {
		return fmt.Errorf("%w: a takeover from no authority", ErrContradiction)
	}
	if (t.Start == (record.Hash{})) == (t.Baseline == (record.Hash{})) {
		return fmt.Errorf("%w: a takeover needs the first baseline or a start, and not both", ErrContradiction)
	}
	for _, w := range t.Witnesses {
		if !slices.Contains(lineage, w.Authority) {
			return fmt.Errorf("%w: a sealed disk of an authority that is none of the predecessors", ErrContradiction)
		}
	}
	if slices.ContainsFunc(slices.Concat(t.Lost, t.LostPartners, t.LostThirds), func(h record.Hash) bool { return !slices.Contains(lineage, h) }) {
		return fmt.Errorf("%w: a lost disk of an authority that is none of the predecessors", ErrContradiction)
	}
	for _, e := range t.Equivalents {
		if e.Authority == successor {
			return fmt.Errorf("%w: a copy of the successor's own journals in its takeover", ErrContradiction)
		}
	}
	return t.eachFrame(t.Journals, false)
}

// FrameCheck is what Check asks of each frame of the Journals, for one who has them one after the other. Only Successor has to be there.
func (t Takeover) FrameCheck() func(raw []byte) error { return t.frameCheck(false) }

// eachFrame checks of every frame in journals whether it is of the successor.
func (t Takeover) eachFrame(journals []Journal, own bool) error {
	check := t.frameCheck(own)
	for _, j := range journals {
		for _, raw := range j.Frames {
			if err := check(raw); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t Takeover) frameCheck(own bool) func(raw []byte) error {
	c := &lineage{authority: t.Successor}
	return func(raw []byte) error {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrContradiction, err)
		}
		if c.has(ref.Stream) == own {
			return nil
		}
		if own {
			return fmt.Errorf("%w: a frame of an authority before, beside the evidence of the takeover", ErrContradiction)
		}
		return fmt.Errorf("%w: a frame of the successor in the evidence of its takeover", ErrContradiction)
	}
}

// Lineage are the hashes of the predecessors, oldest first, and of the successor. Each is there once.
func (t Takeover) Lineage() (predecessors []record.Hash, successor record.Hash, err error) {
	seen := map[record.Hash]bool{}
	for _, a := range append(slices.Clone(t.Predecessors), t.Successor) {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, record.Hash{}, err
		}
		if seen[hash] {
			return nil, record.Hash{}, fmt.Errorf("%w: one authority twice in a takeover", ErrContradiction)
		}
		seen[hash] = true
		predecessors = append(predecessors, hash)
	}
	last := len(predecessors) - 1
	return predecessors[:last], predecessors[last], nil
}

// Evidence is what TakeoverOf took, for a Recover with the same result. start is the one that the
// recovery began at, and nil if it began at the first baseline. OwnWrites and OthersWrites are the
// reader's own and stay false.
func (t Takeover) Evidence(start *Start) (RecoverInput, error) {
	if err := t.Check(); err != nil {
		return RecoverInput{}, err
	}
	if start == nil && t.Start != (record.Hash{}) || start != nil && start.Digest != t.Start {
		return RecoverInput{}, fmt.Errorf("%w: the takeover began at another start", ErrContradiction)
	}
	return RecoverInput{Predecessors: t.Predecessors, Successor: t.Successor, Baseline: t.Baseline, Start: start,
		Journals: t.Journals, Equivalents: t.Equivalents, Gone: t.Gone, Witnesses: t.Witnesses, Lost: t.Lost, LostPartners: t.LostPartners, LostThirds: t.LostThirds}, nil
}

// Running is the evidence for a RecoverPrefix of the successor, which runs now. own are its frames
// as they are durable at the caller, with a journal for each admitted node, if only an empty one.
// Nothing else of the caller's disk is taken: a frame of an authority before is refused, since what
// lies before the successor is the same for all who prove. start is that of the takeover, or a
// later one inside the successor, of which the caller made sure itself.
func (t Takeover) Running(own []Journal, start *Start) (RecoverInput, error) {
	_, successor, err := t.Lineage()
	if err != nil {
		return RecoverInput{}, err
	}
	first := start
	if start.within(successor) != nil {
		first = nil
		if t.Start != (record.Hash{}) {
			first = &Start{Digest: t.Start} // it is not begun at, and only named
		}
	}
	in, err := t.Evidence(first)
	if err != nil {
		return RecoverInput{}, err
	}
	if err := t.eachFrame(own, true); err != nil {
		return RecoverInput{}, err
	}
	in.Start, in.Journals = start, slices.Clone(in.Journals)
	for _, j := range own {
		i := slices.IndexFunc(in.Journals, func(x Journal) bool { return x.Node == j.Node })
		if i < 0 {
			in.Journals = append(in.Journals, j)
			continue
		}
		in.Journals[i].Frames = slices.Concat(in.Journals[i].Frames, j.Frames)
	}
	for _, n := range t.Successor.Admitted {
		if !slices.ContainsFunc(own, func(j Journal) bool { return j.Node == n }) {
			return RecoverInput{}, fmt.Errorf("%w: no journal of the admitted node %x under the authority that runs, not even an empty one", ErrWaiting, n[:4])
		}
	}
	return in, nil
}
