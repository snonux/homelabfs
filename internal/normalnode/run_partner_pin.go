package normalnode

import (
	"context"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// The pin of B's copy of A's stream (r15 slice 4d-4g, part 3, slice 3c;
// docs/spec/Transactions/09-one-order-own-writes-recovery.md, item 4, P3). Only
// RoleConfig.runs reaches it.
//
// A slot that B's ordinary role released is its choice in B's RAM and its grant, fragment
// and result in B's copy of A's stream on B's disk. That copy is the second disk of the
// write, so the trim of it keeps every frame from the oldest released slot on. The pin is
// in RAM with the receipts: a B that does not know what was released keeps the whole copy.
//
// The pin has two ends, and both are read from this node's own disk (pinEnds): a
// checkpoint of A's closure there that covers the slot, and a successor that serves. It
// has a bound in bytes (runsConfig.partnerPin): at a full pin B's receiver takes no further
// frame of A's stream (pinFull) and B releases nothing more (releaseOwn). Nothing is
// dropped for room.

const (
	pinReleased = "own writes of A that B released: their fragments and results are only on this disk and A's"
	pinUnknown  = "own writes of A: this launch has no roles of B under the installed authority, and does not know what was released"
	pinEarlier  = "own writes of A under another authority than the installed one: this launch does not know what its B released"
)

// partnerPinDefault is the bound of the pin where none is set: the room of the memory role.
const partnerPinDefault = 64 << 20

// pinEnds is what this node's disk says of the two ends of a pin: what the current
// checkpoint of the installed closure covers of each stream.
type pinEnds []record.SourceCut

// ends reads them. A checkpoint that a resync installed is read whole; for endsWithin a
// readback counts that was less than within ago without an error since (receiver.InstalledReadback). A node whose journals have no disk that it can look at
// has none, so its pins end nowhere.
func (s *roleState) ends(ctx context.Context, a record.NormalAuthority) (pinEnds, error) {
	return s.endsWithin(ctx, a, 0)
}

func (s *roleState) endsWithin(ctx context.Context, a record.NormalAuthority, within time.Duration) (pinEnds, error) {
	e, err := s.closureEnds(ctx, a, within)
	if err != nil {
		return nil, err
	}
	return e.withStart(a, s.cfg.runs.starts)
}

func (s *roleState) closureEnds(ctx context.Context, a record.NormalAuthority, within time.Duration) (pinEnds, error) {
	if s.cfg.runs.cuts != nil {
		return s.cfg.runs.cuts(ctx)
	}
	journals, ok := s.cfg.Journals.(*SharedJournals)
	if !ok {
		return nil, nil
	}
	return closureCutsWithin(ctx, journals.backend, a, &journals.installed, within)
}

// covered is the last frame of stream that the checkpoint covers, 0 for none.
func (e pinEnds) covered(stream record.OriginStream) uint64 {
	if at := slices.IndexFunc(e, func(c record.SourceCut) bool { return c.Stream == stream }); at >= 0 {
		return e[at].Through
	}
	return 0
}

// serves: the checkpoint has frames that were written under a, so a's closure serves, and
// its baseline has what the authorities before it decided: it began from their recovery.
func (e pinEnds) serves(a record.NormalAuthority) bool {
	return slices.ContainsFunc(e, func(c record.SourceCut) bool { return c.Through > 0 && under(a, c.Stream) })
}

// under: stream is one of authority a.
func under(a record.NormalAuthority, stream record.OriginStream) bool {
	return a.Cluster == stream.Cluster && slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool {
		return v.Volume == stream.Volume && v.Generation == stream.Generation && v.Configuration == stream.Configuration && v.Epoch == stream.Epoch
	})
}

// partnerPins are the pins that this node puts on its copy of stream, the journal of
// another node, for the own writes of A that a B released; last is the copy's last frame.
// None without runs. An error: the disk cannot say what its checkpoint covers, and then
// nothing is known to be free.
//
//   - Under the installed authority only B's node pins, and only A's stream: from the first
//     frame of the oldest slot that it released and that the checkpoint of A's closure on
//     this disk does not cover whole, or the whole copy if it has no roles of B: it lost
//     them, or it is another launch of B's node than the one that the authority names.
//   - A copy of a stream of another authority than the installed one is kept whole by every
//     node with runs: it cannot tell who was A and B then, nor what was released. That is
//     more than the rule asks for, never less. It is free once the installed authority,
//     its successor, serves.
//   - A whole copy is kept up to the frame at which it ended when this launch first found
//     frames in it (latched): what a launch before released is below that. A first look
//     that finds the copy empty notes nothing, so a later look pins what the copy then
//     has. A checkpoint that covers the latched frame frees the copy for good.
//
// It is for a trim: the frames go for good, so an installed checkpoint is read whole each time.
func (r *Replication) partnerPins(ctx context.Context, stream record.OriginStream, last uint64) ([]retention.Pin, error) {
	return r.partnerPinsWithin(ctx, stream, last, 0)
}

// partnerPinsWithin is partnerPins for one who deletes nothing (notePin, at each step): a
// readback less than within ago counts.
func (r *Replication) partnerPinsWithin(ctx context.Context, stream record.OriginStream, last uint64, within time.Duration) ([]retention.Pin, error) {
	r.mu.Lock()
	s, a, hash, local := r.roles, r.authority, r.hash, r.local
	r.mu.Unlock()
	if s == nil || s.cfg.runs == nil || a == nil || stream.Origin == local.Node {
		return nil, nil
	}
	installed := under(*a, stream)
	// B's node, not B's launch (P5 of the review of slice 3c): another launch of that node
	// has the same disk and the same copy, and knows less of what was released.
	if installed && (local.Node != a.OwnerPartner.Node || stream.Origin != a.Sequencer.Node) {
		return nil, nil
	}
	ends, err := s.endsWithin(ctx, *a, within)
	if err != nil {
		return nil, fmt.Errorf("the pin of the copy of journal %s: %w", stream.Journal, err)
	}
	pin := retention.Pin{Category: retention.CategoryRecovery, Stream: stream}
	var why string
	var until uint64 // the frame that a checkpoint must cover to free what is pinned now
	switch {
	case !installed && ends.serves(*a):
		return nil, nil
	case !installed:
		why, until = pinEarlier, r.latched(stream, last)
	default:
		p := s.partners.of(hash)
		if p == nil || local != a.OwnerPartner {
			why, until = pinUnknown, r.latched(stream, last)
			break
		}
		r.unlatch(stream) // it knows again; if it loses its roles, the copy's end of then counts
		if pin.From, until = p.oldestReleased(stream, ends.covered(stream)); pin.From == 0 {
			return nil, nil // nothing that is not covered was released: the role and its seal have every slot whole
		}
		why = pinReleased
	}
	if pin.From == 0 && ends.covered(stream) >= until {
		return nil, nil
	}
	pin.ID = fmt.Sprintf("%s. It ends with a checkpoint of A's closure on this disk that covers frame %d (it covers frame %d), or with a successor that serves", why, until, ends.covered(stream))
	return []retention.Pin{pin}, nil
}

// latched is the last frame that the copy of stream had when this launch first found that
// it does not know what was released of it. An empty copy is not that look: a disk that
// is filled again, or a first look before catch-up copied a frame, would otherwise note
// the end 0 and pin nothing of what arrives later (N1 of the review of part 2j).
func (r *Replication) latched(stream record.OriginStream, last uint64) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if end, ok := r.pinEnd[stream]; ok {
		return end
	}
	if last == 0 {
		return 0
	}
	if r.pinEnd == nil {
		r.pinEnd = map[record.OriginStream]uint64{}
	}
	r.pinEnd[stream] = last
	return last
}

func (r *Replication) unlatch(stream record.OriginStream) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pinEnd, stream)
}

// oldestReleased is the lowest frame of stream that belongs to a slot that the ordinary
// role released and that covered, the last frame which a checkpoint covers, does not have
// whole, with that slot's last frame; or 0 if there is none. A slot that the checkpoint
// cuts into is kept whole: a recovery that starts in it would need its beginning. What B forgot by a start that not
// every node has is pinned from covered on, which is the cut of the last one that every node has.
func (p *KeptPartner) oldestReleased(stream record.OriginStream, covered uint64) (from, last uint64) {
	p.lock.Lock()
	defer p.lock.Unlock()
	for _, s := range p.receipts.spans {
		if s.stream == stream && s.last > covered && (from == 0 || s.first < from) {
			from, last = s.first, s.last
		}
	}
	if through := p.receipts.onDisk[stream]; through > covered && (from == 0 || covered+1 < from) {
		from, last = covered+1, max(last, through)
	}
	return from, last
}

// PartnerPin is the status of B's pin of its copy of A's stream, as the catch-up last
// noted it: which authority, from which frame (0: the whole copy), why it holds and which
// end it waits for, and its bytes against its bound. Full: the receiver takes no further
// frame of the stream, and B releases nothing.
type PartnerPin struct {
	Authority    record.Hash
	Stream       record.OriginStream
	From         uint64
	Why          string
	Bytes, Limit int64
	Full         bool
}

func (p *PartnerPin) String() string {
	state := "PIN"
	if p.Full {
		state = "PIN_FULL"
	}
	from := "the whole copy"
	if p.From > 0 {
		from = fmt.Sprintf("from frame %d on", p.From)
	}
	return fmt.Sprintf("%s(partner-copy): authority %x, the copy of journal %s, %s, %d of %d bytes: %s", state, p.Authority[:8], p.Stream.Journal, from, p.Bytes, p.Limit, p.Why)
}

// err is the status of a full pin as an error, or nil.
func (p *PartnerPin) err() error {
	if p == nil || !p.Full {
		return nil
	}
	return fmt.Errorf("%s. B takes no further frame of A's stream and releases nothing until the pin ends: %w", p, fsapi.NoSpace)
}

// PartnerPin is the pin under the installed authority as the catch-up noted it at its last
// step, or nil: there is none, or this node is not its B with runs.
func (r *Replication) PartnerPin() *PartnerPin {
	p := r.pinned.Load()
	r.mu.Lock()
	defer r.mu.Unlock()
	if p == nil || p.Authority != r.hash {
		return nil
	}
	return p
}

// pinsCopy: stream is A's own under the installed authority, and this node is B's with runs.
func (r *Replication) pinsCopy(stream record.OriginStream) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.authority
	return r.roles != nil && r.roles.cfg.runs != nil && a != nil && r.local.Node == a.OwnerPartner.Node && stream.Origin == a.Sequencer.Node && under(*a, stream)
}

// notePin looks at the pin of the copy src of stream, A's own (pinsCopy), and keeps it for
// the receiver, the release and the status. The error is that of a full pin, or of a disk
// that cannot say what it covers; then the note of before stays, which frees nothing.
func (r *Replication) notePin(ctx context.Context, stream record.OriginStream, src *segment.OriginSource) error {
	pins, err := r.partnerPinsWithin(ctx, stream, lastOf(src), receiver.InstalledRecheck)
	if err != nil {
		return err
	}
	if len(pins) == 0 {
		r.pinned.Store(nil)
		r.pinRefused.Store(0)
		return nil
	}
	r.mu.Lock()
	hash, limit := r.hash, int64(partnerPinDefault)
	if r.roles != nil && r.roles.cfg.runs != nil && r.roles.cfg.runs.partnerPin > 0 {
		limit = r.roles.cfg.runs.partnerPin
	}
	r.mu.Unlock()
	p := &PartnerPin{Authority: hash, Stream: stream, From: pins[0].From, Why: pins[0].ID, Bytes: pinnedBytes(src, pins[0].From), Limit: limit}
	// Full also below the bound, if the frame that the receiver refused last still has no room.
	refused := r.pinRefused.Load()
	p.Full = p.Bytes >= p.Limit || refused > 0 && p.Bytes+refused > p.Limit
	r.pinned.Store(p)
	return p.err()
}

// pinFull is receiver.Config.Pinned: a new frame of size bytes for the copy src of stream
// is refused if the pin of that stream would pass its bound with it. It reads what
// notePin kept and the copy, and takes no lock of the node: the receiver holds its own.
func (r *Replication) pinFull(stream record.OriginStream, src *segment.OriginSource, size int) bool {
	p := r.pinned.Load()
	if p == nil || p.Stream != stream {
		return false
	}
	if pinnedBytes(src, p.From)+int64(size) <= p.Limit {
		r.pinRefused.Store(0)
		return false
	}
	r.pinRefused.Store(int64(size))
	return true
}

// pinnedBytes are the bytes of the copy src from frame from on, by whole instances: the
// one that from lies in counts whole, so it is never less than what is pinned.
func pinnedBytes(src *segment.OriginSource, from uint64) (n int64) {
	for _, in := range append(src.LowerInstances(), src.Instances()...) {
		if in.Last >= from {
			n += in.Bytes
		}
	}
	return n
}
