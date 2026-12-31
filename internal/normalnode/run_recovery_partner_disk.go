package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// B's copy of A's stream on B's disk as a journal copy of A, for a recovery (r15 slice
// 4d-4g, part 3, slice 3c; docs/spec/Transactions/09-one-order-own-writes-recovery.md,
// items 1, 2 and 4). It only reads what the sealed disks hold.
//
// A slot that B's ordinary role released is its choice in B's seal and its fragment and
// result on B's disk, where B found them before it forgot them. Nothing else of that copy
// is taken: a frame of it counts only if a choice in B's seal names it (the fragment, by
// its hash) or belongs to the grant of such a choice (the result). So the copy decides no
// slot by itself, and what it lacks makes the recovery wait as before.
//
// B's roles also forget what lies below a start that A and B keep, while another node may lack it
// (docs/spec/Transactions/18-one-node-away.md, item 4). Then the recovery begins at an earlier one, on which all agree, and what
// B's seal lacks in between is on B's disk. There the start decides: it is the proof, by whoever keeps it, of
// each slot up to its cut, and it names the last frame of A's stream there by its hash.

// diskCopies are the copies of other nodes' journals on each sealed disk, by the disk's node.
type diskCopies map[record.UUID]map[record.OriginStream][][]byte

// ofSequencer indexes what the disk of node holds of the journals of a's sequencer: each
// frame by its reference, and the results by their grant.
func (c diskCopies) ofSequencer(node record.UUID, a record.NormalAuthority) (frames map[record.NormalRef][]byte, results map[record.NormalRef][][]byte, err error) {
	frames, results = map[record.NormalRef][]byte{}, map[record.NormalRef][][]byte{}
	for stream, copied := range c[node] {
		if stream.Origin != a.Sequencer.Node {
			continue
		}
		for _, raw := range copied {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, nil, err
			}
			frames[ref] = raw
			if ref.Kind != record.NormalResultKind || ref.Creator != a.Sequencer {
				continue
			}
			rec, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, nil, err
			}
			if p, ok := rec.Payload.(record.NormalResult); ok {
				results[p.Grant] = append(results[p.Grant], raw)
			}
		}
	}
	return frames, results, nil
}

// released completes each copy that a B sealed of A's own work with the frames of the slots
// that B released, or forgot by one of starts, from B's own disk. A copy of another holder, or one whose holder's disk
// was not handed in, stays as it is.
func (c diskCopies) released(predecessors []record.NormalAuthority, copies []origintxn.Equivalent, starts []keptStarts) ([]origintxn.Equivalent, error) {
	out := slices.Clone(copies)
	for i, x := range out {
		for _, a := range predecessors {
			hash, err := record.NormalAuthorityHash(a)
			if err != nil {
				return nil, err
			}
			if hash != x.Authority || x.Missing != a.Sequencer.Node || x.Holder != a.OwnerPartner || c[x.Holder.Node] == nil || x.EndsAt != nil {
				continue
			}
			proven, err := c.proven(x.Holder.Node, a, hash, starts)
			if err != nil {
				return nil, err
			}
			if out[i].Frames, err = c.completed(a, x, proven); err != nil {
				return nil, fmt.Errorf("the copy of A's stream on the disk of B (node %v): %w", x.Holder.Node, err)
			}
		}
	}
	return out, nil
}

// proven are the fragments, choices and results of a's sequencer on the disk of B's node up to the cut of the last start of a that a
// node keeps and whose last frame of that stream this disk has. A copy takes each frame of A in its turn, so the disk
// then has all of the stream that the start was proven from.
func (c diskCopies) proven(node record.UUID, a record.NormalAuthority, hash record.Hash, starts []keptStarts) (out [][]byte, err error) {
	ends := map[record.OriginStream][]record.NormalRef{}
	for _, s := range starts {
		kept, err := s.KeptIn(hash)
		if err != nil {
			return nil, fmt.Errorf("the starts that a node keeps: %w", err)
		}
		for _, k := range kept {
			for _, cut := range k.Sources() {
				if cut.Stream.Origin == a.Sequencer.Node && cut.Last != nil {
					ends[cut.Stream] = append(ends[cut.Stream], *cut.Last)
				}
			}
		}
	}
	for stream, copied := range c[node] {
		var frames [][]byte
		end := 0 // of frames
		for _, raw := range copied {
			if len(ends[stream]) == 0 {
				break
			}
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, err
			}
			if ref.Kind == record.NormalFragmentKind || ref.Kind == record.NormalChoiceKind || ref.Kind == record.NormalResultKind {
				frames = append(frames, raw)
			}
			if slices.Contains(ends[stream], ref) {
				end = len(frames)
			}
		}
		out = append(out, frames[:end]...)
	}
	return out, nil
}

// completed are the frames of x, B's seal under a, with those of proven, and behind them what B's disk has of each
// slot whose choice is in x and whose fragment is not: the slot was released.
func (c diskCopies) completed(a record.NormalAuthority, x origintxn.Equivalent, proven [][]byte) ([][]byte, error) {
	onDisk, results, err := c.ofSequencer(x.Holder.Node, a)
	if err != nil {
		return nil, err
	}
	held := map[record.NormalRef]bool{}
	var choices []record.OriginChoice
	for _, raw := range x.Frames {
		rec, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, err
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, err
		}
		held[ref] = true
		if p, ok := rec.Payload.(record.OriginChoice); ok && rec.Creator == a.Sequencer && ref.Stream.Origin == a.Sequencer.Node {
			choices = append(choices, p)
		}
	}
	frames := slices.Clone(x.Frames)
	for _, raw := range proven {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, err
		}
		if !held[ref] {
			held[ref], frames = true, append(frames, raw)
		}
	}
	for _, choice := range choices {
		var add [][]byte
		for _, f := range choice.Fragment {
			if raw, ok := onDisk[f]; ok && !held[f] {
				add = append(add, raw)
			}
		}
		if len(add) == 0 {
			continue // B's role holds the slot, or its disk has nothing of it
		}
		// A fragment of which the disk has only a part stays a choice without its fragment
		// for the recovery, which waits (origintxn: decisions).
		frames = append(frames, add...)
		for _, raw := range results[choice.Grant] {
			if ref, err := record.NormalReference(raw); err != nil {
				return nil, err
			} else if !held[ref] {
				frames = append(frames, raw)
			}
		}
	}
	return frames, nil
}

// ends says, for a refusal over own writes that nothing decides (origintxn.ErrOwnUndecided),
// where the longest copy of A's stream on another disk ends under each earlier authority,
// and from which slot on nothing is known. The copy lifts no such refusal (part 9, item 2).
func (c diskCopies) ends(predecessors []record.NormalAuthority) string {
	var out []string
	for _, a := range predecessors {
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			continue
		}
		frames, serial := uint64(0), uint64(0)
		for _, streams := range c {
			for stream, copied := range streams {
				highest := map[record.Hash]uint64{}
				for _, raw := range copied {
					err = errors.Join(err, raise(highest, raw))
				}
				if s, of := highest[hash]; stream.Origin == a.Sequencer.Node && of {
					last, e := record.NormalReference(copied[len(copied)-1]) // one that was trimmed has fewer frames, not a lower end
					if err = errors.Join(err, e); e == nil && last.Sequence > frames {
						frames, serial = last.Sequence, s
					}
				}
			}
		}
		switch {
		case err != nil:
			out = append(out, fmt.Sprintf("under authority %x a copy of A's stream cannot be read (%v): from the first slot on nothing is known", hash[:4], err))
		case frames == 0:
			out = append(out, fmt.Sprintf("under authority %x no disk has a copy of A's stream: from the first slot on nothing is known", hash[:4]))
		default:
			out = append(out, fmt.Sprintf("under authority %x the longest copy of A's stream on another disk goes to frame %d, up to slot %d: from slot %d on nothing is known", hash[:4], frames, serial, serial+1))
		}
	}
	return strings.Join(out, "; ")
}
