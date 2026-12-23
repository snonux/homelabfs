package normalnode

import (
	"context"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// PublishedLog is A's published history (sequencer.PublishedHistory) and the
// Machine's Network. The Machine's publishingView records each cut before
// the view makes it visible (R20-2), and Published records it again (a no-op
// then) before forwarding PUBLISHED, so a reader that names the new cut as
// AtLeast, learnt from a READ_REPLY or from PUBLISHED, is never refused as
// invalid (the R11 duty in sequencer.ReadConfig). A conflicting certificate
// at a recorded serial is refused and not sent. Entries are kept for the
// lifetime of the sequencer launch; the read server answers only for what is
// retained.
type PublishedLog struct {
	next sequencer.Network

	mu        sync.Mutex
	published map[uint64]record.SelectedRef
	// sent keeps every PUBLISHED by its grant, for an origin that asks again
	// (again). Only the client path sets it, before the first one.
	sent map[record.NormalRef]record.Published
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
	return &PublishedLog{next: next, published: map[uint64]record.SelectedRef{}}, nil
}

// PublishedAt returns the visible cut A published at serial.
func (p *PublishedLog) PublishedAt(serial uint64) (record.SelectedRef, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ref, ok := p.published[serial]
	return ref, ok
}

// Newest returns the cut A published at the highest recorded serial.
func (p *PublishedLog) Newest() (record.SelectedRef, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var newest record.SelectedRef
	for serial, ref := range p.published {
		if serial > newest.Slot.Serial {
			newest = ref
		}
	}
	return newest, newest.Slot.Serial != 0
}

// Published records the visible cut, then sends. A resend of the same
// certificate is recorded once; a send error keeps the record, since the
// Machine resends the exact message.
//
// Where the message is kept, a send error is none for the Machine: the write is
// published and every proof was held before, so the slot can end. Its origin
// lost the session with the message and gets it again from there.
func (p *PublishedLog) Published(ctx context.Context, to record.Launch, m record.Published) error {
	if _, err := p.record(m.Visible); err != nil {
		return err
	}
	err := p.next.Published(ctx, to, m)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sent == nil {
		return err
	}
	p.sent[m.Grant] = m
	return nil
}

// again sends the PUBLISHED of grant once more, if there was one.
func (p *PublishedLog) again(ctx context.Context, to record.Launch, grant record.NormalRef) (bool, error) {
	p.mu.Lock()
	m, ok := p.sent[grant]
	p.mu.Unlock()
	if !ok {
		return false, nil
	}
	return true, p.next.Published(ctx, to, m)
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

// record adds the visible cut at its serial before it is announced or made
// visible. It reports whether this call added it; a conflicting certificate
// at a recorded serial is refused.
func (p *PublishedLog) record(visible record.SelectedRef) (bool, error) {
	serial := visible.Slot.Serial
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.published[serial]; ok {
		if old != visible {
			return false, fmt.Errorf("normalnode: conflicting PUBLISHED at serial %d: %w", serial, fsapi.Invalid)
		}
		return false, nil
	}
	p.published[serial] = visible
	return true, nil
}

// forget removes a cut that record added and that never became visible.
func (p *PublishedLog) forget(visible record.SelectedRef) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.published[visible.Slot.Serial] == visible {
		delete(p.published, visible.Slot.Serial)
	}
}
