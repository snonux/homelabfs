package normalnode

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// B's ordinary role lets a write of A's own go, and what a seal gives of that role (r15
// slice 4d-4g, part 2; docs/spec/Transactions/08-one-order-own-writes.md, item 4; M1 of the
// review of part 1 and C62 of the review of ad5's 6f-2).
//
// It is the second place where a node forgets bytes that it accepted (the first is
// client_release.go). Both conditions must hold, and nothing else counts for one of them:
// B accepted the slot's result, and B's own disk has A's fragment, choice and result, each
// with the hash that the role holds. Only B's own receiver is asked. Then two disks have
// the write. What stays is the slot's receipt.

// ownReceipts bounds the receipts of released slots that B keeps for the life of its
// process. With that many B releases nothing more, and its room fills.
const ownReceipts = 4096

// receipts are what B keeps of the slots that its ordinary role released: the choice of
// each, which the seal gives, and B's answers, by the frame that each answered, so that a
// repeat of that frame gets the answer that B gave. Under the one lock of B's roles.
type receipts struct {
	limit   int                         // 0: ownReceipts
	choices map[record.NormalRef][]byte // by grant
	answers map[record.NormalRef][]byte
}

// note keeps the receipt of h; false: there is no room for one more.
func (c *receipts) note(h memory.Retained) (bool, error) {
	limit := c.limit
	if limit == 0 {
		limit = ownReceipts
	}
	if _, held := c.choices[h.Grant]; !held && len(c.choices) >= limit {
		return false, nil
	}
	if len(h.Accepted) != 3 {
		return false, fmt.Errorf("normalnode: a slot with its result has %d acceptances: %w", len(h.Accepted), fsapi.Invalid)
	}
	if c.choices == nil {
		c.choices, c.answers = map[record.NormalRef][]byte{}, map[record.NormalRef][]byte{}
	}
	for i, frame := range [][]byte{h.Fragment, h.Choice, h.Result} {
		ref, err := record.NormalReference(frame)
		if err != nil {
			return false, err
		}
		c.answers[ref] = h.Accepted[i].Frame
	}
	c.choices[h.Grant] = h.Choice
	return true, nil
}

// drop forgets the receipt of h again: its slot was not released.
func (c *receipts) drop(h memory.Retained) {
	delete(c.choices, h.Grant)
	for _, frame := range [][]byte{h.Fragment, h.Choice, h.Result} {
		if ref, err := record.NormalReference(frame); err == nil {
			delete(c.answers, ref)
		}
	}
}

// VerifyCoverage is the CoverageVerifier of B's ordinary role, which outlives installs: it
// asks the receiver of the newest one. Without one nothing is released.
func (p *KeptPartner) VerifyCoverage(c memory.Coverage) error {
	p.mu.Lock()
	holds := p.holds
	p.mu.Unlock()
	if holds == nil {
		return fmt.Errorf("%w: this node releases nothing of B's ordinary role", ErrNotReady)
	}
	return ownCopies{self: p.self, holds: holds}.VerifyCoverage(c)
}

// releases sets what says whether B's own disk has a frame; nil: nothing is released.
func (p *KeptPartner) releases(holds holdsFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.holds = holds
}

// release lets go of every slot of B's ordinary role that may go. It reads the disk without
// a time limit, so it runs outside B's lock; the receipt is kept before the role forgets,
// so that a repeat is answered at each moment. A sealed B releases nothing: what its seal
// gave stays what it holds. The error is the first that is more than a copy that is behind.
func (p *KeptPartner) release() (first error) {
	for _, h := range p.Writes().Retained() {
		if h.Result == nil {
			continue
		}
		var room bool
		err := p.Locked(context.Background(), func() (err error) {
			if p.sealed {
				return nil
			}
			room, err = p.receipts.note(h)
			return err
		})
		if err != nil || !room {
			return errors.Join(first, err)
		}
		if err := p.releaseSlot(h); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// releaseSlot asks the role to forget h, whose receipt is kept, and takes the receipt back
// if the role keeps the slot.
func (p *KeptPartner) releaseSlot(h memory.Retained) error {
	result, err := record.NormalReference(h.Result)
	if err == nil {
		err = p.Writes().Release(h.Grant, record.SourceCoverage{Stream: result.Stream, Holder: p.self, Through: result.Sequence, Last: result})
	}
	if err == nil || errors.Is(err, memory.ErrState) { // ErrState: another call released it meanwhile
		return nil
	}
	_ = p.Locked(context.Background(), func() error { p.receipts.drop(h); return nil })
	if errors.Is(err, receiver.ErrNotYet) || errors.Is(err, ErrNotReady) {
		return nil
	}
	return fmt.Errorf("slot %d stays in B's ordinary role: %w", h.Slot.Serial, err)
}

// releaseOwn lets B's ordinary role release what may go, on a node that is B with runs and
// with the release under the installed authority; mine is false on every other node, which
// has nothing to report. The catch-up calls it at each step, as it calls A's release.
func (r *Replication) releaseOwn() (mine bool, err error) {
	r.mu.Lock()
	s, hash := r.roles, r.hash
	mine = s != nil && s.cfg.runs != nil && s.cfg.holds != nil && r.authority != nil && r.local == r.authority.OwnerPartner
	r.mu.Unlock()
	if !mine {
		return false, nil
	}
	p := s.partners.of(hash)
	if p == nil {
		return false, nil
	}
	return true, p.release()
}

// errSealed refuses a step of B's ordinary role behind a seal.
var errSealed = fmt.Errorf("normalnode: B was sealed for a recovery, and its ordinary role takes nothing more: %w", memory.ErrLost)
