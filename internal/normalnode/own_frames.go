package normalnode

// What A must have in its memory before this node calls its journal durable (copy_fill.go).
//
// The frames of the writes go to A by themselves. Three kinds do not: the receiver checkpoints
// and the releases of trims between them, and the first frame if a takeover or the receiver opened the journal. So
//   - right before each DURABLE, on the same connection, A gets every receiver checkpoint
//     that it did not get yet, as the PROGRESS that a push would send later, and every release
//     likewise, and the opening if the receiver wrote it here: the session may be older than that, and its manifest
//     names none then. Both say nothing of a copy as PROGRESS: they are only kept (takeProgress);
//   - this node's manifest names the first frame of its journal, with its hash. An opening is
//     the same for everybody, so A builds it and takes it only if the hash fits.

import (
	"context"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// keptOwn is how many receiver checkpoints, releases and openings of its own a node keeps to send them. They all may
// go in one burst, beside a push, and the inbox of the peer must have room for both (maxInbox).
const keptOwn = 64

// releaseTries is in how many sessions one launch gets the same release or opening. A build that does not know it as PROGRESS
// ends the session over it, and would never come to the delivery that brings it.
const releaseTries = 5

type sentFrame struct {
	ref   record.NormalRef
	frame []byte
}

// ownJournals is what this launch wrote into its own journals. Its lock is a leaf.
type ownJournals struct {
	mu          sync.Mutex
	first       map[record.OriginStream]record.NormalRef
	checkpoints []sentFrame // and releases and the opening, those that not every replica has, in order, keptOwn at most
}

// begins takes a frame that is synced, as it is what a manifest may name: the creator's word
// that it is durable (D2 of the replication protocol).
func (o *ownJournals) begins(ref record.NormalRef) {
	if ref.Sequence != 1 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.first == nil {
		o.first = map[record.OriginStream]record.NormalRef{}
	}
	o.first[ref.Stream] = ref
}

// wrote takes a frame of the receiver (receiver.Config.Wrote) or a release of a trim (retention.TrimConfig.Wrote). If there are too many the
// oldest goes: A has it, or gets it with a delivery.
func (o *ownJournals) wrote(ref record.NormalRef, frame []byte) {
	o.begins(ref)
	if ref.Kind != record.NormalFrontierKind && !onlyKept(ref.Kind) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.checkpoints) == keptOwn {
		o.checkpoints = slices.Delete(o.checkpoints, 0, 1)
	}
	o.checkpoints = append(o.checkpoints, sentFrame{ref, slices.Clone(frame)})
}

// onlyKept are the kinds that go as PROGRESS only to fill a copy. They confirm nothing.
func onlyKept(k uint16) bool {
	return k == record.NormalSourceReleaseKind || k == record.NormalOpen
}

// isOnlyKept says whether frame is one of those, and from wrote it into a journal of its own.
func isOnlyKept(from record.Launch, frame []byte) bool {
	ref, err := record.NormalReference(frame)
	return err == nil && ref.Creator == from && ref.Stream.Origin == from.Node && onlyKept(ref.Kind)
}

// drop lets go of what every replica has of s, and of other journals.
func (o *ownJournals) drop(s record.OriginStream, through uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.checkpoints = slices.DeleteFunc(o.checkpoints, func(f sentFrame) bool { return f.ref.Stream != s || f.ref.Sequence <= through })
}

func (o *ownJournals) kept() []sentFrame {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.checkpoints)
}

// begun is the coverage of the first frame of s for a manifest, or none.
func (o *ownJournals) begun(s record.OriginStream) []record.SourceCoverage {
	o.mu.Lock()
	defer o.mu.Unlock()
	ref, ok := o.first[s]
	if !ok {
		return nil
	}
	return []record.SourceCoverage{{Stream: s, Holder: ref.Creator, Through: 1, Last: ref}}
}

// firstFrame is the first frame of the peer's own journal if m names it. A node that names
// its own also takes a PROGRESS that is older than one it has, and the frame of a lost Sync.
func firstFrame(m record.SessionManifest, peer record.Launch) *record.NormalRef {
	for _, s := range m.Sources {
		if s.Holder == peer && s.Last.Creator == peer && s.Stream.Origin == peer.Node && s.Through == 1 {
			return &s.Last
		}
	}
	return nil
}

// KeepsLostBarrier implements origin.LostBarrierPeer: a node that names its own journal does.
func (s *SessionCarrier) KeepsLostBarrier(to record.Launch) bool {
	l, err := s.link(to)
	return err == nil && l.journal != nil
}

// tellOwn sends to a link what has to be there before a DURABLE.
type tellOwn func(ctx context.Context, l carrierLink)

// told is what one node got as PROGRESS. Its lock is held over the sends, so a DURABLE does
// not overtake a push: both write to the same connection anyway.
type told struct {
	mu      sync.Mutex
	launch  record.Launch
	session record.UUID
	stream  record.OriginStream            // of this node
	upTo    uint64                         // the last checkpoint in stream that was sent
	latest  map[record.OriginStream]uint64 // on session: the last one of each copy
	durable bool                           // on session: a DURABLE went out
	tries   map[uint64]int                 // in stream: the releases and the opening that were sent, and how often
}

func (t *catchUpTransport) toldTo(node record.UUID) *told {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.told[node] == nil {
		t.told[node] = &told{}
	}
	return t.told[node]
}

// tellBefore runs before each DURABLE. It never waits for a disk or an answer. If a send
// fails its connection is closed, and the DURABLE fails too. A peer that did not show yet
// that it takes a PROGRESS gets it as soon as it does (showsItTakes).
func (t *catchUpTransport) tellBefore(ctx context.Context, l carrierLink) {
	d := t.toldTo(l.launch.Node)
	d.mu.Lock()
	defer d.mu.Unlock()
	if t.takesProgress(l.launch) {
		if err := t.sendOwn(ctx, l, d); err != nil {
			t.report("PROGRESS", l.launch.Node, err)
		}
	}
	d.on(l)
	d.durable = true
}

// showsItTakes is told that l's launch opened a bulk connection. If it got a DURABLE before,
// it now gets what belongs before that.
func (t *catchUpTransport) showsItTakes(launch record.Launch) {
	l, err := t.carrier.link(launch)
	if err != nil {
		return
	}
	d := t.toldTo(launch.Node)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session == l.header.Session && d.durable {
		ctx, cancel := context.WithTimeout(t.ctx, pushTimeout)
		defer cancel()
		t.report("PROGRESS", launch.Node, t.sendOwn(ctx, l, d))
	}
}

// on begins l's session. What was on its way as the last one ended may be lost, so a peer
// that takes older ones gets all of it again. Another one would end the session over it.
func (d *told) on(l carrierLink) {
	if d.launch != l.launch {
		d.launch, d.session, d.upTo, d.tries = l.launch, record.UUID{}, 0, nil
	}
	if d.session != l.header.Session {
		d.session, d.latest, d.durable = l.header.Session, map[record.OriginStream]uint64{}, false
		if l.journal != nil {
			d.upTo = 0
		}
	}
}

func (d *told) writes(s record.OriginStream) {
	if d.stream != s {
		d.stream, d.upTo, d.tries = s, 0, nil
	}
}

// triesRelease counts one more try to send the release or opening at this place, if there is one left.
func (d *told) triesRelease(at uint64) bool {
	if d.tries[at] >= releaseTries {
		return false
	}
	if d.tries == nil {
		d.tries = map[uint64]int{}
	}
	d.tries[at]++
	return true
}

// sendOwn sends the receiver checkpoints, releases and the opening that l's peer did not get, in order, each once on a
// session: the same one twice would ask for a new start. It needs d.mu.
func (t *catchUpTransport) sendOwn(ctx context.Context, l carrierLink, d *told) error {
	d.on(l)
	if t.own == nil {
		return nil
	}
	for _, f := range t.own.kept() {
		d.writes(f.ref.Stream)
		if f.ref.Sequence <= max(d.upTo, t.table.durable(l.launch, d.stream)) {
			continue
		}
		r, err := record.DecodeNormal(f.frame)
		if err != nil {
			return err
		}
		if onlyKept(f.ref.Kind) && !d.triesRelease(f.ref.Sequence) {
			continue
		}
		if err := t.carrier.send(ctx, l, transport.Progress, transport.Control, f.frame); err != nil {
			return err
		}
		d.upTo = f.ref.Sequence
		if p, ok := r.Payload.(record.NormalFrontier); ok {
			d.latest[p.Stream] = f.ref.Sequence
		}
	}
	return nil
}

// confirmed is how far every one of replicas has s, by its checkpoints.
func (t *catchUpTransport) confirmed(replicas []record.Launch, s record.OriginStream) uint64 {
	if len(replicas) == 0 {
		return 0
	}
	through := t.table.durable(replicas[0], s)
	for _, l := range replicas[1:] {
		through = min(through, t.table.durable(l, s))
	}
	return through
}
