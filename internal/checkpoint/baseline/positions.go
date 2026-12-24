package baseline

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/logicalview"
)

// positions are the first and the last sequence in the volume that some consecutive claims
// changed, or zeros for none. Each operation must have the position after the one before it
// (task 9d5, slice 6c6): an image may have no receipts below its floor, and what they said
// is in the claims only as long as none is missing there.
type positions struct{ first, last uint64 }

// claim adds the operations of c. One without an effect has none.
func (p *positions) claim(c logicalview.Claim) error {
	if c.Evidence.NoEffect {
		return nil
	}
	for _, op := range c.Stage.Operations {
		if op.Position.Sequence == 0 {
			return fmt.Errorf("%w: slot %d has an operation without a position", ErrInvalid, c.Stage.Slot.Serial)
		}
		if err := p.join(positions{op.Position.Sequence, op.Position.Sequence}); err != nil {
			return err
		}
	}
	return nil
}

// join adds the positions of the claims that follow.
func (p *positions) join(next positions) error {
	switch {
	case next.first == 0:
		return nil
	case p.first == 0:
		p.first = next.first
	case next.first != p.last+1:
		return fmt.Errorf("%w: an operation at position %d follows the one at %d", ErrInvalid, next.first, p.last)
	}
	p.last = next.last
	return nil
}

// endsAtImage wants the last operation to be the one that made the files of b. A baseline
// without files (Listed) has none to compare.
func (b Baseline) endsAtImage(done positions) error {
	if at := b.Snapshot.Image; at.Volume.Valid() && done.last != 0 && done.last != at.Position.Sequence {
		return fmt.Errorf("%w: the claims end at position %d and the files are at %d", ErrInvalid, done.last, at.Position.Sequence)
	}
	return nil
}
