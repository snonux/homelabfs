package diskfill

// The partner of a successor that never served loses its disk: between the commit of a takeover and the first write (docs/spec/Takeover/24-a-new-disk.md,
// "Behind the commit"). The disk of a partner cannot be filled else, as it alone can know of a write that a client was told of. Here the
// journal of the sequencer shows that there is none: a client is told of a write only behind a grant, and a sequencer has each grant on its disk before
// anybody gets it. B is the third node then.

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// thirdOf is the node of a that has no role.
func thirdOf(a record.NormalAuthority) (third record.UUID) {
	for _, node := range a.Admitted {
		if node != a.Sequencer.Node && node != a.OwnerPartner.Node {
			third = node
		}
	}
	return third
}

// idle refuses a frame that is there only once an authority serves.
func (w *walk) idle(ref record.NormalRef) error {
	if !w.h.unserved {
		return nil
	}
	if !normalnode.IdleKind(ref.Kind) {
		return fmt.Errorf("frame %d, of kind %d, shows that the volume served under the authority of now, and this node is the partner there: its disk alone can have known of a write that a client "+
			"was told of. If the sequencer still runs, take the volume over at that node without this one (takeover-start --owner-stays)", ref.Sequence, ref.Kind)
	}
	if ref.Creator == w.h.authority.Sequencer && ref.Stream.Origin == ref.Creator.Node && ref.Sequence == 1 {
		w.opened = true
	}
	return nil
}

// prepared wants the frame that the sequencer wrote before the commit, as without it its disk lost something. And it wants the picture to be from behind the
// last moment in which this authority could serve: the launch that it names for the sequencer is over, as a later one of that node joined the authority there.
func (w *walk) prepared() error {
	s := w.h.authority.Sequencer
	if !w.opened {
		return refused("%s has no frame of launch %s, which the authority of now names for it and which wrote one before the commit. So it is not known whether the volume served", nameA, s.Incarnation)
	}
	joins, err := w.h.joinsOf(w.h.disks[1])
	if err != nil {
		return refused("%s: %w", nameA, err)
	}
	for _, j := range joins {
		if j.Daemon.Node == s.Node && j.Daemon != s {
			return nil
		}
	}
	return refused("%s shows no work, and not that launch %s is over, which the authority of now names for it: the volume may have served since that picture. First make a new picture of the sequencer as it is, and give this "+
		"again. If it says then that the volume served, take it over at the sequencer (takeover-start --owner-stays), and do not start that again. Only if it says this once more: start the sequencer's guest and daemon "+
		"again, wait until it follows the authority, and take one more picture", nameA, s.Incarnation)
}
