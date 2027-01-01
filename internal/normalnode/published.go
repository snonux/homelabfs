package normalnode

import (
	"context"
	"fmt"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// PublishedLog is A's published history (sequencer.PublishedHistory) and the
// Machine's Network. It is RAM of one launch under one authority: no sync writes it, so a
// power cut ends all of it, and a successor starts with an empty one and takes no old cut
// over (docs/spec/Transactions/07-one-order-visible-cuts.md). The Machine's publishingView
// records each cut before the view makes it visible (R20-2), the transaction service does
// the same for the cut of a COMMITTED COMPLETE (Note), and Published records it again (a no-op
// then) before forwarding PUBLISHED, so a reader that names the new cut as
// AtLeast, learnt from a READ_REPLY or from PUBLISHED, is never refused as
// invalid (the R11 duty in sequencer.ReadConfig). A conflicting certificate
// at a recorded serial is refused and not sent. Entries are kept for the
// lifetime of the sequencer launch, or until every origin has its answers (answers.dropBelow); a
// reader that names an older cut passes, as the view is beyond it.
type PublishedLog struct {
	next sequencer.Network
	answers
	// frames has A's acceptances, from which an entry learns what to answer an origin
	// that asks again. Only the client path sets it, before the first slot; without
	// it the entries have the cuts alone.
	frames sequencer.Frames
	// base is Machine.Base, or nil for 0.
	base func() uint64
	// unfinished is the first entry that did not become complete, or nil.
	unfinished atomic.Pointer[error]
}

var (
	_ sequencer.Network          = (*PublishedLog)(nil)
	_ sequencer.PublishedHistory = (*PublishedLog)(nil)
)

// NewPublishedLog wraps the Machine's network.
func NewPublishedLog(next sequencer.Network) (*PublishedLog, error) {
	if next == nil {
		return nil, fmt.Errorf("normalnode: no sequencer network")
	}
	return &PublishedLog{next: next}, nil
}

var _ fsservice.TransactionCuts = (*PublishedLog)(nil)

// Note records the one cut of a transaction, that of its COMMITTED COMPLETE, before the
// view shows it, as publishingView does for an ordinary write
// (docs/spec/Transactions/07-one-order-visible-cuts.md, item 3). The service calls it under
// A's stream lock, once COMPLETE is protected. The entry stays the cut alone: a transaction
// has no result of an origin, so finish never completes it, and nothing releases or retires
// over it. No other phase slot comes here, so the serials of the log have gaps.
func (p *PublishedLog) Note(cut record.SelectedRef) (bool, error) { return p.noteTransaction(cut) }

// TakeBack forgets a cut that Note added and that the view refused. No reply named it.
func (p *PublishedLog) TakeBack(cut record.SelectedRef) { p.forget(cut) }

// generations is what a generation has beyond the serial of its slot.
func (p *PublishedLog) generations() uint64 {
	if p.base == nil {
		return 0
	}
	return p.base()
}

// Published records the visible cut, then sends. A resend of the same
// certificate is recorded once; a send error keeps the record, since the
// Machine resends the exact message.
//
// Where the table can answer, a send error is none for the Machine: the write is
// published and every proof was held before, so the slot can end. Its origin
// lost the session with the message and gets it again from there.
func (p *PublishedLog) Published(ctx context.Context, to record.Launch, m record.Published) error {
	if _, err := p.record(m.Visible); err != nil {
		return err
	}
	err := p.next.Published(ctx, to, m)
	if a := p.complete(m.Visible.Slot.Serial); a != nil && a.published(p.generations()) == m {
		return nil
	}
	return err
}

// finished completes the entry of a slot that the view published. The slot is
// published whatever happens here, so an error is only kept for the report
// (Replication.AnswersFault): without a complete entry the memory role answers.
func (p *PublishedLog) finished(e logicalview.Evidence) {
	if p.frames == nil || len(e.Acceptances) == 0 {
		return
	}
	frame, ok := p.frames.Frame(e.Acceptances[len(e.Acceptances)-1])
	err := fmt.Errorf("normalnode: A does not hold its acceptance: %w", fsapi.Unavailable)
	if ok {
		err = p.finish(e, frame)
	}
	if err != nil {
		err = fmt.Errorf("slot %d is published, but its answer is only in the memory role: %w", e.Selected.Slot.Serial, err)
		p.unfinished.CompareAndSwap(nil, &err)
	}
}

// again sends the PUBLISHED of the slot that a is about once more, if there was one. a
// is the acceptance that the memory role gives again. An incomplete entry has the cut
// alone, but a names the rest: the role accepted one result for the slot, the one that
// was published. It counts only for an acceptance of a result, and once the Machine is
// done with the slot (open is false): until then the Machine must take its step.
//
// The cut of a transaction is no slot of an origin's write: an acceptance that names its
// serial is refused, and nothing is sent. No role of A gives one today; without this an
// entry that has the cut alone would be answered with whatever the acceptance names.
//
// Of a slot that dropBelow took nothing is sent, as its origin said that it has all: the acceptance was late.
func (p *PublishedLog) again(ctx context.Context, to record.Launch, a record.MemoryAcceptance, open bool) (bool, error) {
	if p.over(a.Slot) {
		return true, nil
	}
	if p.ofTransaction(a.Slot.Serial) {
		return false, fmt.Errorf("normalnode: an acceptance of an ordinary write at serial %d, which is the cut of a transaction: %w", a.Slot.Serial, fsapi.Invalid)
	}
	if done := p.complete(a.Slot.Serial); done != nil {
		if done.grant.ref() != a.Grant {
			return false, nil
		}
		return true, p.next.Published(ctx, to, done.published(p.generations()))
	}
	cut, ok := p.PublishedAt(a.Slot.Serial)
	if !ok || open || a.Phase != resultPhase || cut.Slot != a.Slot {
		return false, nil
	}
	return true, p.next.Published(ctx, to, record.Published{Grant: a.Grant, Selected: cut, Result: a.Target, Visible: cut, Generation: p.generations() + cut.Slot.Serial})
}

// Reply forwards a REQUEST reply.
func (p *PublishedLog) Reply(ctx context.Context, to record.Launch, r record.RequestReply) error {
	return p.next.Reply(ctx, to, r)
}

// Grant forwards a grant frame.
func (p *PublishedLog) Grant(ctx context.Context, to record.Launch, frame []byte) error {
	return p.next.Grant(ctx, to, frame)
}

// Selected forwards a selection certificate.
func (p *PublishedLog) Selected(ctx context.Context, to record.Launch, frame []byte) error {
	return p.next.Selected(ctx, to, frame)
}
