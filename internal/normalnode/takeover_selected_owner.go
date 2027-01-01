package normalnode

// The certificate of a promise at a sequencer that stays while another node is given up (tasks n15 and hb5;
// docs/spec/Takeover/23-a-new-partner.md, "What the owner looks at first", and 25-a-third-node-given-up.md).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// ownerFillTime bounds how long one look fills the copies of the lost node. The next look goes on.
const ownerFillTime = 5 * time.Second

// selectedHere is TakeoverSelected at the sequencer in the launch that the authority names. The certificates are in its own journal. The choice
// behind each one of the lost node's slots has to be on a disk that stays, or the attempt would wait for good behind C1. So first the copy of that
// node's journal here is brought as far as the certificates go, from the memory of this launch.
func (n *Node) selectedHere(ctx context.Context, a record.NormalAuthority, lost record.UUID) (ref record.NormalRef, ok bool, err error) {
	c := n.catchUp.Load()
	if c.self != a.Sequencer {
		return ref, false, fmt.Errorf("normalnode: this node is launch %s, and the sequencer of the authority is %s: what that one selected last is not known here", c.self.Incarnation, a.Sequencer.Incarnation)
	}
	if n.repl.retired.hasStopped() {
		return ref, false, fmt.Errorf("normalnode: the view of this A contradicts the checkpoint on its disk. Such an A does not stay: the way on is %s", takeover.NeedsTakeover)
	}
	own, err := c.lookAtOwn(ctx, a, &segment.OriginLooks{})
	if err != nil {
		return ref, false, err
	}
	var journals []*segment.OriginSource
	for _, s := range own {
		if s.err != nil || s.src == nil {
			return ref, false, errors.Join(fmt.Errorf("normalnode: the own journal %s cannot be read", s.stream.Journal), s.err)
		}
		journals = append(journals, s.src)
	}
	// Read before the coverage: a slot that is selected later is of a later look. The last one of D5 and C1 is behind the stop of D3.
	ref, choice, ok, err := lastSelection(ctx, journals)
	if err != nil {
		return ref, false, err
	}
	if err := n.fillsLost(ctx, a, lost, choice); err != nil {
		return record.NormalRef{}, false, fmt.Errorf("normalnode: the journal of the lost node is not whole in the copy here: %w", err)
	}
	return ref, ok, nil
}

// keptByLost are the nodes of which the disk of the lost one can have the only copy of a choice: that one, and one that keeps no copy of
// the volume, as it waits for the word of one other disk (second_disk.go) and nobody asks it.
func keptByLost(a record.NormalAuthority, lost record.UUID) []record.UUID {
	return append(slices.Clone(survey.NoCopy(a)), lost)
}

// fillsLost brings the copies here of the journals of keptByLost up to the last choice that is selected, and fails if one stays behind. The
// coverage of the sequencer has every slot that it published, and choice is that of the last certificate, which it may have died on. It
// asks nothing of a right, so it also works once a step of the attempt stopped this node. The node that stays reports its journals itself.
func (n *Node) fillsLost(ctx context.Context, a record.NormalAuthority, lost record.UUID, choice record.NormalRef) error {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	_, installed, generation, ok := n.repl.installedAt()
	f := n.filler()
	if !ok || installed != hash || n.repl.roles == nil || f == nil {
		return errors.New("this launch does not have the memory of the authority")
	}
	cl, err := n.repl.roles.closureFor(hash)
	if err != nil {
		return err
	}
	var covered []record.SourceCoverage
	if err := cl.serial.quiet(func() error {
		covered = cl.machine.Coverage()
		return nil
	}); err != nil {
		return err
	}
	if choice.Sequence > 0 { // selected, so it was durable at its origin
		covered = append(covered, record.SourceCoverage{Stream: choice.Stream, Holder: choice.Creator, Through: choice.Sequence, Last: choice})
	}
	end := time.Now().Add(ownerFillTime)
	of := keptByLost(a, lost)
	for _, s := range covered {
		if !slices.Contains(of, s.Stream.Origin) {
			continue
		}
		if err := f.fill(ctx, cl, generation, s, end); err != nil {
			return err
		}
	}
	return nil
}
