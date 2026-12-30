// Package ownerlog reads what the origin node of a replicated volume has in its own journal:
// the changes of a range of slots, in their order. The smoke adapter copies the frames from
// that node's disk (docs/Live-smoke-tests.md, "A volume on three nodes"). It asks no daemon
// and changes nothing.
package ownerlog

import (
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNotYet is in the error for frames that can still become complete: the node writes the
// end of a change after its client has the answer.
var ErrNotYet = errors.New("the journal does not have it all yet")

// Range names the stream, whose Journal is not asked for, and the slots after From up to To.
type Range struct {
	Stream   record.OriginStream
	From, To uint64
}

// head is the envelope of a frame, which has the whole length at sizeAt (record.DecodeNormal).
const head, sizeAt = 24, 16

// slot is what the stream says of one change.
type slot struct {
	grant  record.NormalGrant
	ref    record.NormalRef // of the grant
	choice uint8
	result *record.NormalResult
}

// Changes takes the frames of one journal in the order of their numbers. Each slot of the
// range must be there exactly once with its grant, the origin's choice and the result, each
// bound to the others and to the slot before. It returns the changes that were chosen; a
// declined one changed nothing.
func Changes(frames []byte, want Range) ([]record.Mutation, error) {
	if want.To <= want.From {
		return nil, fmt.Errorf("no slots after %d up to %d", want.From, want.To)
	}
	l := log{want: want, slots: map[uint64]*slot{}}
	for len(frames) != 0 {
		size := uint64(head)
		if len(frames) >= head {
			size = uint64(binary.BigEndian.Uint32(frames[sizeAt:]))
		}
		if size < head || size > record.MaxFrame {
			return nil, fmt.Errorf("after frame %d comes one of %d bytes", l.last, size)
		}
		if size > uint64(len(frames)) {
			return nil, fmt.Errorf("%w: it ends within the frame after %d", ErrNotYet, l.last)
		}
		if err := l.frame(frames[:size]); err != nil {
			return nil, fmt.Errorf("frame after %d: %w", l.last, err)
		}
		frames = frames[size:]
	}
	return l.changes()
}

type log struct {
	want   Range
	stream *record.OriginStream
	last   uint64
	slots  map[uint64]*slot
}

func (l *log) frame(raw []byte) error {
	r, err := record.DecodeNormal(raw)
	if err != nil {
		return err
	}
	if l.stream == nil {
		s := l.want.Stream
		s.Journal = r.Stream.Journal // the first frame says which it is
		l.stream, l.last = &s, r.Sequence-1
	}
	if r.Stream != *l.stream || r.Creator.Node != l.want.Stream.Origin {
		return fmt.Errorf("it is of stream %+v, not of %+v", r.Stream, *l.stream)
	}
	if r.Sequence != l.last+1 {
		return fmt.Errorf("it has the number %d", r.Sequence)
	}
	l.last = r.Sequence
	switch p := r.Payload.(type) {
	case record.OriginFragment:
		return l.fragment(p)
	case record.OriginChoice:
		s, err := l.of(p.Slot, p.Grant)
		if err != nil {
			return err
		}
		if s.choice != 0 {
			return fmt.Errorf("a second choice for slot %d", p.Slot.Serial)
		}
		s.choice = p.Choice
	case record.NormalResult:
		s, err := l.of(p.Selected.Slot, p.Grant)
		if err != nil {
			return err
		}
		value := s.grant.Result
		if s.choice == 2 {
			value = s.grant.NoEffectResult
		}
		if s.choice == 0 || s.result != nil || !reflect.DeepEqual(p.Value, value) {
			return fmt.Errorf("the result of slot %d follows no choice, is the second one or not what was granted", p.Selected.Slot.Serial)
		}
		s.result = &p
	case record.OriginOpen, record.OriginSeal, record.NormalFrontier, record.NormalBarrier, record.MemoryAcceptance:
	default:
		return fmt.Errorf("it is %T, which nobody here can judge", p)
	}
	return nil
}

func (l *log) fragment(p record.OriginFragment) error {
	g, err := record.DecodeNormal(p.GrantBytes)
	if err != nil {
		return err
	}
	grant, ok := g.Payload.(record.NormalGrant)
	if !ok {
		return fmt.Errorf("it grants %T, which nobody here can judge", g.Payload)
	}
	ref, err := record.NormalReference(p.GrantBytes)
	if err != nil {
		return err
	}
	if grant.Origin != *l.stream {
		return fmt.Errorf("the grant is for %+v", grant.Origin)
	}
	if l.slots[grant.Slot.Serial] != nil {
		return fmt.Errorf("a second grant for slot %d", grant.Slot.Serial)
	}
	l.slots[grant.Slot.Serial] = &slot{grant: grant, ref: ref}
	return nil
}

// of is the slot that a choice or result names, if it is of that very grant.
func (l *log) of(at record.OrderedSlot, grant record.NormalRef) (*slot, error) {
	s := l.slots[at.Serial]
	if s == nil || s.grant.Slot != at || s.ref != grant {
		return nil, fmt.Errorf("it is of slot %d, of which no such grant came before it", at.Serial)
	}
	return s, nil
}

func (l *log) changes() ([]record.Mutation, error) {
	var out []record.Mutation
	if before := l.slots[l.want.From]; l.want.From != 0 && (before == nil || before.result == nil) {
		return nil, fmt.Errorf("%w: slot %d, the one before the first, has no result", ErrNotYet, l.want.From)
	}
	for n := l.want.From + 1; n <= l.want.To; n++ {
		s := l.slots[n]
		if s == nil || s.choice == 0 || s.result == nil {
			return nil, fmt.Errorf("%w: slot %d of %d has no grant to this node, no choice or no result", ErrNotYet, n, l.want.To)
		}
		if before := l.slots[n-1]; before != nil && (s.grant.Predecessor == nil || *s.grant.Predecessor != before.result.Selected) {
			return nil, fmt.Errorf("slot %d does not follow the one before it", n)
		}
		if s.choice == 2 {
			continue
		}
		if s.grant.Result.Code != 0 {
			return nil, fmt.Errorf("slot %d was chosen with the result %d", n, s.grant.Result.Code)
		}
		out = append(out, s.grant.Mutation)
	}
	return out, nil
}
