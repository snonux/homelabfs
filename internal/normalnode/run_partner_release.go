package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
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
// process or until a start covers them (partnerForget). With that many B releases nothing more, and its room fills.
const ownReceipts = 4096

// receipts are what B keeps of the slots that its ordinary role released: the choice of
// each, which the seal gives, and B's answers, by the frame that each answered, so that a
// repeat of that frame gets the answer that B gave. Under the one lock of B's roles.
type receipts struct {
	limit   int                         // 0: ownReceipts
	choices map[record.NormalRef][]byte // by grant
	answers map[record.NormalRef][]byte
	spans   map[record.NormalRef]slotSpan // by grant, for the pin of B's copy (run_partner_pin.go)
	// gone is the last frame of each stream whose slot has no receipt any more (forget).
	gone map[record.OriginStream]uint64
	// onDisk is the last frame of each stream up to which B's roles hold nothing any more, by a start.
	onDisk map[record.OriginStream]uint64
}

func (c *receipts) keepOnDisk(stream record.OriginStream, through uint64) {
	if c.onDisk == nil {
		c.onDisk = map[record.OriginStream]uint64{}
	}
	c.onDisk[stream] = max(c.onDisk[stream], through)
}

// slotSpan is where a released slot lies in A's stream: from its grant to its result.
type slotSpan struct {
	stream      record.OriginStream
	first, last uint64
	serial      uint64
	frames      []record.NormalRef // that B answered
}

// forget drops the receipts of the slots before the one with serial below. A sends none of their
// frames again, as it has granted a later slot; a copy that is late is of no use to it.
func (c *receipts) forget(below uint64) {
	for grant, s := range c.spans {
		if s.serial >= below {
			continue
		}
		for _, ref := range s.frames {
			delete(c.answers, ref)
		}
		delete(c.choices, grant)
		delete(c.spans, grant)
		if c.gone == nil {
			c.gone = map[record.OriginStream]uint64{}
		}
		c.gone[s.stream] = max(c.gone[s.stream], s.last)
	}
}

// late reports a frame of A of a slot that has no receipt any more.
func (c *receipts) late(ref record.NormalRef) bool {
	return ref.Sequence <= c.gone[ref.Stream]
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
		c.choices, c.answers, c.spans = map[record.NormalRef][]byte{}, map[record.NormalRef][]byte{}, map[record.NormalRef]slotSpan{}
	}
	span := slotSpan{stream: h.Grant.Stream, first: h.Grant.Sequence, last: h.Grant.Sequence, serial: h.Slot.Serial}
	for i, frame := range [][]byte{h.Fragment, h.Choice, h.Result} {
		ref, err := record.NormalReference(frame)
		if err != nil {
			return false, err
		}
		c.answers[ref] = h.Accepted[i].Frame
		span.frames = append(span.frames, ref)
		span.first, span.last = min(span.first, ref.Sequence), max(span.last, ref.Sequence)
	}
	c.choices[h.Grant], c.spans[h.Grant] = h.Choice, span
	return true, nil
}

// drop forgets the receipt of h again: its slot was not released.
func (c *receipts) drop(h memory.Retained) {
	delete(c.choices, h.Grant)
	delete(c.spans, h.Grant)
	for _, frame := range [][]byte{h.Fragment, h.Choice, h.Result} {
		if ref, err := record.NormalReference(frame); err == nil {
			delete(c.answers, ref)
		}
	}
}

// VerifyCoverage is the CoverageVerifier of B's ordinary role. It reads no disk: it runs
// under B's lock, in the step that forgets, and takes only the frames that release found on
// B's own disk right before (onDisk), as B's own word.
func (p *KeptPartner) VerifyCoverage(c memory.Coverage) error {
	if c.Source.Holder != p.self {
		return fmt.Errorf("normalnode: node %s's word about a copy, not this node's: %w", c.Source.Holder.Node, fsapi.Permission)
	}
	if !slices.Contains(c.Frames, c.Source.Last) {
		return fmt.Errorf("normalnode: coverage ends at a frame that the memory role does not hold: %w", fsapi.Invalid)
	}
	for _, f := range c.Frames {
		if !slices.Contains(p.onDisk, f) {
			return fmt.Errorf("%w: frame %d was not looked for on B's disk", receiver.ErrNotYet, f.Sequence)
		}
	}
	return nil
}

// releases sets what says whether B's own disk has a frame; nil: nothing is released.
func (p *KeptPartner) releases(holds holdsFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.holds = holds
}

// release lets go of every slot of B's ordinary role that may go. The error is the first
// that is more than a copy that is behind.
//
// It reads the disk without a time limit, so that read has no lock and no right: a disk
// that hangs holds up no step of B and no Drain of a takeover. The step that forgets is
// short and has both: B's right as the memory (right; PartnerMemory), without which a
// stopped B does nothing (Takeover part 14), and B's lock, under which it looks whether B
// was sealed meanwhile. The receipt is noted in that same step, so that a slot is in the
// role or in the receipts at each moment, never in both: a seal takes it from one.
func (p *KeptPartner) release(right func() (func(), error)) (first error) {
	p.mu.Lock()
	holds := p.holds
	p.mu.Unlock()
	if holds == nil {
		return nil
	}
	for _, h := range p.Writes().Retained() {
		if h.Result == nil {
			continue
		}
		frames, err := framesOf(h)
		if err == nil {
			err = holds(context.Background(), frames)
		}
		if err == nil {
			var full bool
			if full, err = p.forget(right, h, frames); full {
				return errors.Join(first, err)
			}
		}
		if err != nil && first == nil && !errors.Is(err, receiver.ErrNotYet) && !errors.Is(err, ErrNotReady) {
			first = fmt.Errorf("slot %d stays in B's ordinary role: %w", h.Slot.Serial, err)
		}
	}
	return first
}

// framesOf are the frames of A that the role forgets with h.
func framesOf(h memory.Retained) (frames []record.NormalRef, err error) {
	for _, raw := range [][]byte{h.Fragment, h.Choice, h.Result} {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, err
		}
		frames = append(frames, ref)
	}
	return frames, nil
}

// forget is the step that lets h go, whose frames B's disk has: under B's right and B's
// lock. A B that is stopped or sealed forgets nothing, and that is no error. full: the
// receipts have no room, and nothing more is released.
func (p *KeptPartner) forget(right func() (func(), error), h memory.Retained, frames []record.NormalRef) (full bool, err error) {
	leave, err := right()
	if err != nil {
		return true, nil // stopped: nothing of B's roles is stepped without the right
	}
	defer leave()
	err = p.Locked(context.Background(), func() error {
		if p.sealed {
			full = true
			return nil
		}
		// Another release may have let the slot go since this one read the role. Then its
		// receipt is that release's: this step notes none and takes none back (F1 of the
		// review of part 2b), so that the slot is never in neither.
		if now, held := p.Writes().Holding(h.Grant); !held || len(now.Accepted) != len(h.Accepted) {
			return nil
		}
		room, err := p.receipts.note(h)
		if err != nil || !room {
			full = !room
			return err
		}
		p.onDisk = frames
		result := frames[len(frames)-1]
		err = p.Writes().Release(h.Grant, record.SourceCoverage{Stream: result.Stream, Holder: p.self, Through: result.Sequence, Last: result})
		p.onDisk = nil
		if err != nil {
			p.receipts.drop(h) // the role keeps the slot, and answers for it; this step noted the receipt
		}
		return err
	})
	return full, err
}

// partnerForget lets B's roles forget the slots before the one of the start at, which A and B keep
// (docs/spec/Transactions/15-memory-below-a-start.md, item 6). mine is false
// on every node but B. The error is that of a B that a takeover stopped: it keeps all that it has.
func (r *Replication) partnerForget(hash record.Hash, at keepstore.KeptStart) (mine bool, err error) {
	r.mu.Lock()
	s := r.roles
	mine = s != nil && s.cfg.runs != nil && r.hash == hash && r.authority != nil && r.local == r.authority.OwnerPartner
	r.mu.Unlock()
	if !mine {
		return false, nil
	}
	p := s.partners.of(hash)
	if p == nil {
		return false, nil
	}
	leave, err := r.partnerRight(hash)
	if err != nil {
		return true, err
	}
	defer leave()
	return true, p.Locked(context.Background(), func() error {
		if p.sealed {
			return errSealed
		}
		p.Phases().Forget(at.Serial)
		p.receipts.forget(at.Serial)
		for _, c := range at.Sources() { // the copies of them are the only ones here now
			p.receipts.keepOnDisk(c.Stream, c.Through)
		}
		return nil
	})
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
	if err := r.PartnerPin().err(); err != nil {
		return true, err // at a full pin B releases nothing more, and its ordinary role fills
	}
	return true, p.release(func() (func(), error) { return r.partnerRight(hash) })
}

// errSealed refuses a step of B's ordinary role behind a seal.
var errSealed = fmt.Errorf("normalnode: B was sealed for a recovery, and its ordinary role takes nothing more: %w", memory.ErrLost)
