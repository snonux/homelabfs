package survey

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// writers follows who writes the work in one journal. An origin that came back goes on in the journal of the launch before it
// (docs/design/Lab-mount.md, "Again"), and it begins there with its LifetimeReport about that one. So the launches are in one
// order, and none is mixed with the next one. A journal that is not so has two writers: no choice in it can be told from one
// that its launch had no right to make any more, so the disk counts as not read. What only a recovery wrote has no order,
// as each launch that reports puts it behind the work, whoever did that.
type writers struct {
	authority record.Hash
	last      record.Launch
	over      []record.Launch // before last, in their order
}

// wrote takes the next frame of the journal.
func (w *writers) wrote(ref record.NormalRef, r record.NormalRecord) error {
	if segment.RecoveryKind(ref.Kind) || ref.Creator == w.last {
		return nil
	}
	if w.last == (record.Launch{}) {
		w.last = ref.Creator
		return nil
	}
	p, report := r.Payload.(record.LifetimeReport)
	if !report || p.Old != w.last || p.Successor != ref.Creator || p.Authority != w.authority {
		return fmt.Errorf("launch %s goes on behind launch %s without its report about that one: this journal has two writers", ref.Creator.Incarnation, w.last.Incarnation)
	}
	for _, l := range w.over {
		if l == ref.Creator {
			return fmt.Errorf("launch %s comes back behind launch %s: this journal has two writers", l.Incarnation, w.last.Incarnation)
		}
	}
	w.over, w.last = append(w.over, w.last), ref.Creator
	return nil
}
