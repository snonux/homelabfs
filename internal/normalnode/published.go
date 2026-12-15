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
// Machine's Network. It records each PUBLISHED before forwarding it, so a
// reader that names the new cut as AtLeast is never refused as invalid (the
// R11 duty in sequencer.ReadConfig). A conflicting certificate at a recorded
// serial is refused and not sent. Entries are kept for the lifetime of the
// sequencer launch; the read server answers only for what is retained.
type PublishedLog struct {
	next sequencer.Network

	mu        sync.Mutex
	published map[uint64]record.SelectedRef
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
func (p *PublishedLog) Published(ctx context.Context, to record.Launch, m record.Published) error {
	serial := m.Visible.Slot.Serial
	p.mu.Lock()
	old, ok := p.published[serial]
	if ok && old != m.Visible {
		p.mu.Unlock()
		return fmt.Errorf("normalnode: conflicting PUBLISHED at serial %d: %w", serial, fsapi.Invalid)
	}
	p.published[serial] = m.Visible
	p.mu.Unlock()
	return p.next.Published(ctx, to, m)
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
