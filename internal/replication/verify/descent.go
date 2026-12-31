package verify

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// descent says that a view at visible (nil: nothing yet) shows the image at head.
type descent struct {
	visible *record.SelectedRef
	head    record.SelectedRef
}

// Descends implements logicalview.Descender: only phase slots without an effect lie
// between the view's visible cut and head. Without Transactions.Runs it is STALE, as
// any predecessor but the visible cut then is. The caller holds the lock under which A
// writes its chain, as for every use of Transactions.Frames.
func (v *Verifier) Descends(ctx context.Context, visible, head *record.SelectedRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.txns == nil || !v.txns.Runs {
		return fsapi.Stale
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.descends(visible, head)
}

// Reaches proves, as Descends, that no slot between shown and head changed an image, for a caller that
// then drops the frames below head. A proof for shown that goes further is enough, and it stays: a
// stage in flight may need just that one (provedAbove), and frames below its head may be gone. So head
// must lie on the chain that A wrote, as the slot of A's own start does; that is not checked then.
func (v *Verifier) Reaches(ctx context.Context, shown, head *record.SelectedRef) error {
	v.mu.Lock()
	further := head != nil && v.proved != nil && samePredecessor(v.proved.visible, shown) && v.proved.head.Slot.Serial > head.Slot.Serial
	v.mu.Unlock()
	if further {
		return ctx.Err()
	}
	return v.Descends(ctx, shown, head)
}

// descends proves each slot once: it stops at what it proved for the same visible cut.
// That cut must be one that this verifier trusts. v.mu is held.
func (v *Verifier) descends(visible, head *record.SelectedRef) error {
	if samePredecessor(visible, head) {
		return nil
	}
	if head == nil {
		return reject(fsapi.Stale, "the view shows more than the predecessor")
	}
	stop := visible
	switch {
	case v.proved != nil && samePredecessor(v.proved.visible, visible):
		if v.proved.head == *head {
			return nil
		}
		if v.proved.head.Slot.Serial < head.Slot.Serial {
			stop = &v.proved.head
		}
	case !samePredecessor(v.trusted, visible) && (v.selected == nil || !samePredecessor(v.selected, visible)):
		return reject(fsapi.Stale, "the visible cut is not the trusted one")
	}
	if err := record.VerifyTxnUnseen(v.hash, v.authority.Sequencer, *head, stop, v.chain()); err != nil {
		return evidenceError(err)
	}
	d := descent{head: *head}
	if visible != nil {
		cut := *visible
		d.visible = &cut
	}
	v.proved = &d
	return nil
}

// provedAbove reports whether previous is a head that was proved over the cut that a new
// stage builds on: the last accepted one, or the trusted one if none was accepted. A
// second certificate for a slot already selected is not admitted this way, because
// advance made its predecessor the trusted cut. v.mu is held.
func (v *Verifier) provedAbove(previous *record.SelectedRef) bool {
	if v.proved == nil || previous == nil || v.proved.head != *previous {
		return false
	}
	if v.selected != nil {
		return samePredecessor(v.selected, v.proved.visible)
	}
	return samePredecessor(v.trusted, v.proved.visible)
}

// chain is A's transaction chain and, with Runs, the ordinary slots beside it: a phase
// slot may name one as its predecessor.
func (v *Verifier) chain() record.TxnFrames {
	if !v.txns.Runs {
		return v.txns.Frames
	}
	return mixedChain{v.txns.Frames, v.frames}
}

type mixedChain struct {
	record.TxnFrames
	ordinary Frames
}

func (c mixedChain) Frame(ref record.NormalRef) ([]byte, bool) {
	if raw, ok := c.TxnFrames.Frame(ref); ok {
		return raw, true
	}
	return c.ordinary.Frame(ref)
}
