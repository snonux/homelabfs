package origin

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// An origin that keeps no copy of the volume (a fourth node; docs/design/Fourth-node.md, "What a
// takeover needs of D"). Its journal is on its own disk, and A has the rest in memory only. So if
// A and this node were lost, or A were lost and this node stayed away, nobody could tell what a
// selected slot of it did. With Config.Covered its choice goes to A only once a replica other
// than A has it on its disk, and with it the fragment, which lies before it. A selects no slot
// without the choice. So every choice that was ever selected is on two disks, one of which a
// takeover reads, and a slot of which none has a choice was promised to nobody.
//
// A DECLINE waits too, though its slot has no effect with or without it: then a selected slot
// without a choice is always a loss, and no reader has to guess what it was.

// uncovered reports that op's choice has to wait for a second disk.
func (o *Origin) uncovered(op *operation) bool {
	return o.cfg.Covered != nil && !o.cfg.Covered(*op.choice)
}

// SecondDisk sends each choice that waited for a second disk and has it now. The caller calls it
// whenever Config.Covered may say more than before. After an error it ends the session with A,
// and Resume sends the choice on the next one. A gated origin sends nothing.
func (o *Origin) SecondDisk(ctx context.Context) error {
	if o.cfg.Covered == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.waiting) == 0 {
		return nil
	}
	leave, err := o.enter()
	if err != nil {
		return nil
	}
	defer leave()
	for id, frame := range o.waiting {
		op := o.ops[id]
		if op != nil && o.uncovered(op) {
			continue
		}
		delete(o.waiting, id)
		if op == nil { // answered without it, and so decided: A needs it no more. No way there is known
			continue
		}
		if err := o.sendOwn(ctx, [][]byte{frame}); err != nil {
			return err
		}
	}
	return nil
}

// waits notes that frame, op's choice, goes to A later.
func (o *Origin) waits(op *operation, frame []byte) {
	if o.waiting == nil {
		o.waiting = map[record.UUID][]byte{}
	}
	o.waiting[op.id] = frame
}
