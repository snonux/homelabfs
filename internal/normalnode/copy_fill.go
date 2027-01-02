package normalnode

// A fills its own copy of a journal that stays behind (docs/design/Core-client-release.md, "A
// copy that stays behind"). A write is acknowledged from its origin's disk and A's memory, and
// the frames reach A's disk with the next delivery. An origin that stops before that leaves
// frames that only its own disk and A's memory have. No checkpoint could be made then, the view
// gave no claim up any more, and all writes ended.
//
// A gives those frames to its own receiver, which takes them as from a delivery: in order,
// synced, and compared with what is there. Only exact bytes from the origin count, only
// up to where the origin has called its journal durable, and only if none is missing.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

const (
	// keptFrames and keptBytes bound the receiver checkpoints that one journal of another
	// node may keep here, and keptJournals how many journals do. An origin writes about one
	// a second for each of its copies.
	keptFrames   = 512
	keptBytes    = 512 << 10
	keptJournals = 8
	// copyPatience is how long the copy of an origin that has a session may stand still
	// before A fills it: a few delivery passes.
	copyPatience = 3 * time.Second
	// handOverLimit bounds how long a node that stops goes on sending its last frames, and
	// handOverPoll is the pause between two looks. A copy confirms about once a second.
	handOverLimit = 3 * time.Second
	handOverPoll  = 50 * time.Millisecond
	// goneLimit bounds what one step of the catch-up fills for nodes that are gone: the
	// other nodes wait for its end. The next step goes on.
	goneLimit = 2 * time.Second
)

// keptProgress has the receiver checkpoints and releases that came as PROGRESS and that this node's copy
// of their journal does not have yet. They lie between the frames of the writes, and nothing
// else brings them outside of a delivery. Its lock is a leaf (progressTable).
type keptProgress struct {
	mu       sync.Mutex
	journals map[record.OriginStream]map[record.NormalRef][]byte
}

// keep keeps frame, a PROGRESS that the table took from its creator. What is over a bound is
// not kept: the older ones are those that the copy needs first.
func (k *keptProgress) keep(from record.Launch, frame []byte) {
	ref, err := record.NormalReference(frame)
	if err != nil || ref.Creator != from || ref.Stream.Origin != from.Node {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	kept, bytes := k.journals[ref.Stream], len(frame)
	for _, raw := range kept {
		bytes += len(raw)
	}
	if kept == nil && len(k.journals) >= keptJournals || len(kept) >= keptFrames || bytes > keptBytes {
		return
	}
	if kept == nil {
		if k.journals == nil {
			k.journals = map[record.OriginStream]map[record.NormalRef][]byte{}
		}
		kept = map[record.NormalRef][]byte{}
		k.journals[ref.Stream] = kept
	}
	kept[ref] = slices.Clone(frame)
}

// drop lets go of what the copies have, by through, and of journals that are not of epoch.
func (k *keptProgress) drop(epoch uint64, through func(record.OriginStream) uint64) {
	ends := map[record.OriginStream]uint64{}
	for _, s := range k.streams() {
		if s.Epoch == epoch {
			ends[s] = through(s) // may wait for a copy's disk
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for s, kept := range k.journals {
		if s.Epoch != epoch {
			delete(k.journals, s)
			continue
		}
		for ref := range kept {
			if ref.Sequence <= ends[s] {
				delete(kept, ref)
			}
		}
		if len(kept) == 0 {
			delete(k.journals, s)
		}
	}
}

func (k *keptProgress) streams() (out []record.OriginStream) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for s := range k.journals {
		out = append(out, s)
	}
	return out
}

// each calls visit for every kept frame of s until that fails.
func (k *keptProgress) each(s record.OriginStream, visit func(record.NormalRef, []byte) error) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	for ref, raw := range k.journals[s] {
		if err := visit(ref, raw); err != nil {
			return err
		}
	}
	return nil
}

// copyFiller fills this node's copies from its memory.
type copyFiller struct {
	kept      *keptProgress
	connected func(record.Launch) bool         // there is a session with this launch
	through   func(record.OriginStream) uint64 // the end of the own copy
	ingest    func(ctx context.Context, generation uint64, frame []byte) (receiver.Reply, error)
	begins    func(node record.UUID) (record.NormalRef, bool) // the first frame of its journal, by its manifest
	limits    segment.OriginLimits                            // of the journals here
}

// filler is that of a running node, or nil without a catch-up.
func (n *Node) filler() *copyFiller {
	c := n.catchUp.Load()
	if c == nil {
		return nil
	}
	return c.filler()
}

func (c *CatchUp) filler() *copyFiller {
	return &copyFiller{kept: &c.transport.kept, through: c.copyThrough, ingest: c.ingestOwn, connected: c.transport.connected,
		begins: c.transport.carrier.begins, limits: c.journals.limits}
}

// fillGone is the step of A's catch-up for a node that has no session any more. A client was told
// of its last write from its own disk and A's memory. If that disk is lost now, or comes back as
// an older one, A's memory is the only place that has it, and it ends with A's process. So A
// does not leave it to the next checkpoint, which an idle volume may not make.
//
// A session of every node does not say that nothing is left to do: a node can be back in another
// launch before A looked. So only the same launches as in the last step that found all of it here
// spare A the look.
func (c *CatchUp) fillGone(ctx context.Context, a record.NormalAuthority, generation uint64) {
	cl := c.repl.clientClosure()
	if cl == nil {
		return
	}
	here := map[record.Launch]bool{}
	for _, l := range c.transport.carrier.readyLinks() {
		here[l.launch] = true
	}
	if c.gone.spares(here, len(a.Admitted)-1) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, goneLimit)
	defer cancel()
	whole, err := c.filler().fillGone(ctx, cl, c.self.Node, generation, time.Now().Add(goneLimit))
	c.gone.looked(here, whole)
	c.o.Report("copy of a node that is gone", record.UUID{}, err)
}

// goneLooks remembers with which launches A had a session when nothing was left to do.
type goneLooks struct{ whole map[record.Launch]bool }

func (g *goneLooks) spares(here map[record.Launch]bool, others int) bool {
	return len(here) >= others && maps.Equal(here, g.whole)
}

func (g *goneLooks) looked(here map[record.Launch]bool, whole bool) {
	if g.whole = nil; whole {
		g.whole = here
	}
}

// fillGone fills the copies of the nodes without a session, up to what they called durable. A
// copy that took something in this call is no error: the next one goes on. whole says that nothing
// is left to do for it.
func (f *copyFiller) fillGone(ctx context.Context, cl *closure, self record.UUID, generation uint64, end time.Time) (whole bool, _ error) {
	var covered []record.SourceCoverage
	if err := cl.serial.Sequence(ctx, func(context.Context) error {
		// The write under way too, once A certified it: the certificate names a frame of C then, and
		// if C is gone in that moment nothing else ever writes that frame down.
		covered = append(cl.machine.Coverage(), cl.machine.Chosen()...)
		return nil
	}); err != nil {
		return false, nil // A's right is stopped, or its stream is busy: the next step asks again
	}
	var errs error
	whole = true
	for _, s := range covered {
		from := f.through(s.Stream)
		if s.Stream.Origin == self || from >= s.Through || f.connected(s.Holder) {
			continue
		}
		if err := f.fill(ctx, cl, generation, s, end); err != nil && f.through(s.Stream) == from {
			errs = errors.Join(errs, err)
		}
		whole = whole && f.through(s.Stream) >= s.Through
	}
	return whole, errs
}

func (t *catchUpTransport) connected(l record.Launch) bool {
	return slices.ContainsFunc(t.carrier.readyLinks(), func(link carrierLink) bool { return link.launch == l })
}

// handOver sends what a node that stops wrote since the last delivery, and waits until the
// copies have it. The node's clients write nothing any more, and it still has its sessions.
// It is no more than a courtesy, which a crash does not have: A fills its copy without it.
func (c *CatchUp) handOver() {
	r := c.current()
	if r == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), handOverLimit)
	defer cancel()
	// Only what is there now. The other nodes may write on, and A writes a frame for each of
	// their writes until its sessions end, so what comes later has no end.
	last := r.own.Next() - 1
	owed := func(o delivery.Obligation) bool {
		return c.transport.connected(o.Replica) && (o.Stream != r.own.Stream() || o.From <= last)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for r.delivery.owes(ctx, owed) {
			select {
			case <-ctx.Done():
			case <-time.After(handOverPoll):
			}
		}
	}()
	select {
	case <-done:
	case <-ctx.Done(): // a pass may still wait for a peer; the end of ctx ends it
	}
}

func (c *CatchUp) copyThrough(s record.OriginStream) uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.round == nil || c.round.receiver == nil {
		return 0
	}
	return c.round.receiver.Status(s).Through
}

// ingestOwn gives the receiver of generation's round a frame that this node forwards to itself.
// The append is not cut by ctx: one that ends in the middle closes the copy.
func (c *CatchUp) ingestOwn(ctx context.Context, generation uint64, frame []byte) (receiver.Reply, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.round == nil || c.round.receiver == nil || c.round.generation != generation {
		return receiver.Reply{}, fmt.Errorf("%w: no receiver of this install runs", ErrNotReady)
	}
	return c.ingestLate(context.WithoutCancel(ctx), c.round, c.self.Node, frame)
}

// fill brings the own copy of s.Stream to s.Through, or leaves it as it is if a frame between
// is missing or does not fit. It stops at end; the next pass goes on.
func (f *copyFiller) fill(ctx context.Context, cl *closure, generation uint64, s record.SourceCoverage, end time.Time) error {
	from := f.through(s.Stream)
	if from >= s.Through {
		return nil
	}
	frames, err := f.missing(cl, s, from)
	if err != nil {
		return err
	}
	for i, frame := range frames {
		if err := ctx.Err(); err != nil {
			return err
		}
		at := from + uint64(i) + 1
		if !time.Now().Before(end) {
			return fmt.Errorf("the copy of node %s was filled up to frame %d of %d so far", s.Stream.Origin, at-1, s.Through)
		}
		reply, err := f.ingest(ctx, generation, frame)
		if err != nil {
			return fmt.Errorf("frame %d of node %s into its copy: %w", at, s.Stream.Origin, err)
		}
		if reply.Action != receiver.Appended && reply.Action != receiver.Duplicate {
			return fmt.Errorf("the copy of node %s does not take frame %d: %s", s.Stream.Origin, at, refusal(reply.Action))
		}
	}
	return nil
}

func refusal(a receiver.Action) string {
	switch a {
	case receiver.Blocked:
		return "make room on A's disk"
	case receiver.Conflict:
		return "it is in conflict, only a takeover helps"
	}
	return "it ends earlier now"
}

// missing returns the frames of s behind from, in order, if this node's memory has every one:
// those of the writes in the FrameStore, the syncs in the memory role, and the origin's
// receiver checkpoints. The last one must be the very frame that the origin called durable.
// Two different frames for one place are never decided here.
func (f *copyFiller) missing(cl *closure, s record.SourceCoverage, from uint64) ([][]byte, error) {
	if s.Holder.Node != s.Stream.Origin || s.Last.Stream != s.Stream || s.Last.Sequence != s.Through {
		return nil, fmt.Errorf("node %s did not itself call its journal durable up to %d", s.Stream.Origin, s.Through)
	}
	type held struct {
		ref record.NormalRef
		raw []byte
	}
	found := map[uint64]held{}
	add := func(ref record.NormalRef, raw []byte) error {
		if ref.Stream != s.Stream || ref.Sequence <= from || ref.Sequence > s.Through {
			return nil
		}
		if ref.Creator != s.Holder {
			return fmt.Errorf("frame %d of node %s in A's memory is of another launch, only a takeover helps", ref.Sequence, s.Stream.Origin)
		}
		if old, twice := found[ref.Sequence]; twice && old.ref != ref {
			return fmt.Errorf("two different frames %d of node %s are in A's memory", ref.Sequence, s.Stream.Origin)
		}
		found[ref.Sequence] = held{ref, raw}
		return nil
	}
	err := errors.Join(f.kept.each(s.Stream, add), f.opening(s, add))
	for _, ref := range cl.frames.Refs() {
		if raw, ok := cl.frames.Frame(ref); ok {
			err = errors.Join(err, add(ref, raw))
		}
	}
	for _, ref := range cl.recipient.HeldBarriers() {
		if raw, ok := cl.recipient.Barrier(ref); ok {
			err = errors.Join(err, add(ref, raw))
		}
	}
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for at := from + 1; at <= s.Through; at++ {
		h, ok := found[at]
		if !ok {
			return nil, fmt.Errorf("frame %d of node %s is not in A's memory, only a takeover helps", at, s.Stream.Origin)
		}
		out = append(out, h.raw)
	}
	if found[s.Through].ref != s.Last {
		return nil, fmt.Errorf("frame %d of node %s in A's memory is not the one that it called durable", s.Through, s.Stream.Origin)
	}
	return out, nil
}

// opening adds the first frame of s if the origin named an opening as that, with its hash. It
// comes from nowhere else but a delivery. Everybody builds the same one (receiver.OpeningOf);
// with other limits than here its hash differs, and it is not taken.
func (f *copyFiller) opening(s record.SourceCoverage, add func(record.NormalRef, []byte) error) error {
	if f.begins == nil {
		return nil
	}
	want, ok := f.begins(s.Stream.Origin)
	if !ok || want.Stream != s.Stream || want.Creator != s.Holder {
		return nil
	}
	raw, err := record.EncodeNormal(receiver.OpeningOf(s.Stream, s.Holder, f.limits))
	if err != nil {
		return err
	}
	if ref, err := record.NormalReference(raw); err != nil || ref != want {
		return err
	}
	return add(want, raw)
}

// awaitNew has every admitted node's journal in a copy before the inventory lists the copies:
// a node that stopped before its first delivery has none, and without it there is no
// checkpoint. It counts what the node called durable, and the first frame that its manifest
// named.
func (e *checkpointEvidence) awaitNew(ctx context.Context, cl *closure) error {
	if e.p.filler == nil {
		return nil
	}
	f := e.p.filler()
	if f == nil {
		return nil
	}
	var covered []record.SourceCoverage
	if err := cl.serial.Sequence(ctx, func(context.Context) error {
		covered = cl.machine.Coverage()
		return nil
	}); err != nil {
		return err
	}
	covered = append(covered, f.named(e.a, covered)...)
	return e.await(ctx, cl, func() (out []record.SourceCoverage) {
		for _, s := range covered {
			if s.Stream.Origin != e.a.Sequencer.Node && f.through(s.Stream) == 0 {
				out = append(out, s)
			}
		}
		return out
	})
}

// named are the journals under a of which nothing is in covered, and whose node named a first frame.
func (f *copyFiller) named(a record.NormalAuthority, covered []record.SourceCoverage) (out []record.SourceCoverage) {
	if f.begins == nil {
		return nil
	}
	for _, node := range a.Admitted {
		ref, ok := f.begins(node)
		if !ok || ref.Stream != originStream(a, node, ref.Stream.Journal) || slices.ContainsFunc(covered, func(s record.SourceCoverage) bool { return s.Stream == ref.Stream }) {
			continue
		}
		out = append(out, record.SourceCoverage{Stream: ref.Stream, Holder: ref.Creator, Through: ref.Sequence, Last: ref})
	}
	return out
}

// awaitCopies waits until A's disk holds what the cut rests on: a checkpoint of what only A's
// memory holds would name frames that A cannot show after a restart. Usually the next delivery
// brings them. A copy whose origin has no session any more, or that stands still, is filled
// from A's memory. After copyWait the capture is given up.
func (e *checkpointEvidence) awaitCopies(ctx context.Context, cl *closure, covered []record.SourceCoverage) error {
	return e.await(ctx, cl, func() []record.SourceCoverage { return e.behind(covered) })
}

func (e *checkpointEvidence) await(ctx context.Context, cl *closure, behindNow func() []record.SourceCoverage) error {
	end := time.Now().Add(e.p.copyWait)
	still := map[record.OriginStream]standing{}
	var last error
	for {
		behind := behindNow()
		if len(behind) == 0 {
			return nil
		}
		if !time.Now().Before(end) {
			return last // nil: SnapshotCut.View names the stream
		}
		if e.p.filler != nil {
			if f := e.p.filler(); f != nil {
				err := f.fillStanding(ctx, cl, e.generation, behind, still, end)
				if err == nil || last == nil || time.Now().Before(end) { // else the time is up, which says less
					last = err
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cutPoll):
		}
	}
}

// standing is where a copy ended, and since when.
type standing struct {
	through uint64
	since   time.Time
}

// fillStanding fills those of behind whose turn it is. The first error stays until none is
// left to report.
func (f *copyFiller) fillStanding(ctx context.Context, cl *closure, generation uint64, behind []record.SourceCoverage, still map[record.OriginStream]standing, end time.Time) error {
	var first error
	for _, s := range behind {
		at, seen := still[s.Stream]
		if now := f.through(s.Stream); !seen || at.through != now {
			at = standing{through: now, since: time.Now()}
			still[s.Stream] = at
		}
		if f.connected(s.Holder) && time.Since(at.since) < copyPatience {
			continue
		}
		if err := f.fill(ctx, cl, generation, s, end); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// behind are those of covered whose copy on A's disk ends before them.
func (e *checkpointEvidence) behind(covered []record.SourceCoverage) (out []record.SourceCoverage) {
	for _, s := range e.others {
		instances, end := s.Source.Instances(), uint64(0)
		if n := len(instances); n > 0 {
			end = instances[n-1].Last
		}
		for _, c := range covered {
			if c.Stream == s.Stream && c.Through > end {
				out = append(out, c)
			}
		}
	}
	return out
}
