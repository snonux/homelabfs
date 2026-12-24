package normalnode

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// PublishedLog is A's published history (sequencer.PublishedHistory) and the
// Machine's Network. The Machine's publishingView records each cut before
// the view makes it visible (R20-2), and Published records it again (a no-op
// then) before forwarding PUBLISHED, so a reader that names the new cut as
// AtLeast, learnt from a READ_REPLY or from PUBLISHED, is never refused as
// invalid (the R11 duty in sequencer.ReadConfig). A conflicting certificate
// at a recorded serial is refused and not sent. Entries are kept for the
// lifetime of the sequencer launch (answers); the read server answers only for
// what is retained.
type PublishedLog struct {
	next sequencer.Network
	answers
	// frames has A's acceptances, from which an entry learns what to answer an origin
	// that asks again. Only the client path sets it, before the first slot; without
	// it the entries have the cuts alone.
	frames sequencer.Frames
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
	if a := p.complete(m.Visible.Slot.Serial); a != nil && a.published() == m {
		return nil
	}
	return err
}

// finished completes the entry of a slot that the view published. It fails for no
// one: without a complete entry the memory role answers, as before the table.
func (p *PublishedLog) finished(e logicalview.Evidence) {
	if p.frames == nil || len(e.Acceptances) == 0 {
		return
	}
	if frame, ok := p.frames.Frame(e.Acceptances[len(e.Acceptances)-1]); ok {
		_ = p.finish(e, frame)
	}
}

// again sends the PUBLISHED of the slot that a is about once more, if there was one.
func (p *PublishedLog) again(ctx context.Context, to record.Launch, a record.MemoryAcceptance) (bool, error) {
	done := p.complete(a.Slot.Serial)
	if done == nil || done.grant.ref() != a.Grant {
		return false, nil
	}
	return true, p.next.Published(ctx, to, done.published())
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
