package survey

import (
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Left is a frame of a report of an earlier attempt: its name, and what it says of the journals. The bytes of all of
// them would not fit into the memory of a node that reported often (task ad5, review of T8, C2).
type Left struct {
	Ref       record.NormalRef
	says      []selection.Statement
	frontiers []selection.Statement // each record of one report says the same ones, and they share them
	selected  uint64
}

// Leaver makes a Left of each such frame of one journal, in their order.
type Leaver struct {
	scope
	last []selection.Statement
}

// NewLeaver is one for the reports against a.
func NewLeaver(a record.NormalAuthority) (*Leaver, error) {
	c, err := scopeOf(a)
	return &Leaver{scope: c}, err
}

// AttemptOf is the attempt whose report the frame raw is a part of. ok is false if it is a part of none. size is that of the
// frame as its reporter made it, whoever keeps it.
func AttemptOf(raw []byte) (attempt record.UUID, size int, ok bool, err error) {
	r, _, err := decode(raw)
	switch p := r.Payload.(type) {
	case record.OriginCloseReport:
		return p.Promise.Transition, len(raw), true, err
	case record.ForwardedReport:
		return p.Transition, len(p.Frame), true, err
	}
	return attempt, 0, false, err
}

// nameSize is about what a NormalRef takes in memory, or a statement with one.
const nameSize = 320

// Leave keeps of raw what Seal takes from it. size is about what that takes in memory.
func (l *Leaver) Leave(raw []byte) (out Left, size int, err error) {
	r, ref, err := decode(raw)
	if err != nil {
		return out, 0, err
	}
	says, front := sayings{scope: l.scope}, sayings{scope: l.scope}
	payload := r.Payload
	if f, ok := payload.(record.ForwardedReport); ok {
		inner, original, err := decode(f.Frame)
		if err != nil {
			return out, 0, fmt.Errorf("the enclosed frame: %w", err)
		}
		says.walk(reflect.ValueOf(f))
		says.ref(original)
		payload = inner.Payload
	}
	report, ok := payload.(record.OriginCloseReport)
	if !ok {
		return out, 0, fmt.Errorf("%w: frame %d is no report", ErrInput, ref.Sequence)
	}
	front.walk(reflect.ValueOf(report.Frontiers))
	report.Frontiers = nil
	says.walk(reflect.ValueOf(report))
	if err := errors.Join(says.unknown, front.unknown); err != nil {
		return out, 0, err
	}
	size = nameSize * (1 + len(says.statements))
	if n := len(front.statements); n > 0 && reflect.DeepEqual(front.statements, l.last) {
		front.statements = l.last
	} else if n > 0 {
		l.last = front.statements
		size += nameSize * n
	}
	return Left{ref, says.statements, front.statements, max(says.selected, front.selected)}, size, nil
}

// held is a frame of a journal as the reader has it: its bytes, or what is left of it.
type held struct {
	raw  []byte
	left *Left
}

// inOrder are all frames of j. One that has no name goes where it stands: whoever reads it finds the error.
func (j Journal) inOrder() []held {
	out := make([]held, 0, len(j.Frames)+len(j.Left))
	left := j.Left
	for _, raw := range j.Frames {
		if len(left) > 0 {
			ref, err := record.NormalReference(raw)
			for err == nil && len(left) > 0 && left[0].Ref.Sequence < ref.Sequence {
				out, left = append(out, held{left: &left[0]}), left[1:]
			}
		}
		out = append(out, held{raw: raw})
	}
	for i := range left {
		out = append(out, held{left: &left[i]})
	}
	return out
}

// Last is the name of the last frame of j, nil if there is none.
func (j Journal) Last() (last *record.NormalRef, err error) {
	if n := len(j.Frames); n > 0 {
		ref, err := record.NormalReference(j.Frames[n-1])
		if err != nil {
			return nil, err
		}
		last = &ref
	}
	if n := len(j.Left); n > 0 && (last == nil || j.Left[n-1].Ref.Sequence > last.Sequence) {
		last = &j.Left[n-1].Ref
	}
	return last, nil
}

// Has reports whether ref is a frame of j. The frames follow each other.
func (j Journal) Has(ref record.NormalRef) bool {
	if j.Stream != ref.Stream {
		return false
	}
	if slices.ContainsFunc(j.Left, func(l Left) bool { return l.Ref == ref }) {
		return true
	}
	i, found := slices.BinarySearchFunc(j.Frames, ref.Sequence, func(raw []byte, want uint64) int {
		at, err := record.NormalReference(raw)
		switch {
		case err != nil || at.Sequence > want:
			return 1
		case at.Sequence < want:
			return -1
		}
		return 0
	})
	if !found {
		return false
	}
	got, err := record.NormalReference(j.Frames[i])
	return err == nil && got == ref
}
