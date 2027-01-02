package normalnode

// Trims of every stream a node holds (task gb5;
// docs/spec/Checkpoints-W3-daemon-wiring.md): its current own stream, the own
// streams of its earlier lifetimes, and its copies of other nodes' streams. The
// catch-up service runs them one after another on one goroutine, each as a pass
// of retention.go under a lease of its own. No daemon has a lease holder yet,
// so only tests set CatchUpOptions.Retention.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// reclaimDirectory holds the reclaim intents, beside the stream trees.
const reclaimDirectory = "origin-reclaim-v3"

// CatchUpRetention turns the trims on. The fields are those of
// RetentionOptions.
type CatchUpRetention struct {
	Leases         RetentionLeaser
	WindowFrames   uint64
	Interval       time.Duration
	ReleaseTimeout time.Duration
	Records        SnapshotRecords
}

// startTrims adds the trims to the round r, whose delivery loop runs already.
// The reserve stays on in the own stream until the daemon ends.
func (c *CatchUp) startTrims(ctx context.Context, a record.NormalAuthority, r *catchUpRound) error {
	o := c.o.Retention
	if err := errors.Join(makeReclaimDirectory(ctx, c.journals.backend), emptyTrash(ctx, c.journals.backend)); err != nil {
		return err
	}
	if err := c.reserve(ctx, a, r.own); err != nil {
		return fmt.Errorf("retention needs a stream with more or larger instances: %w", err)
	}
	c.transport.table.keepOlder()
	c.looked(nil)
	r.trims = &retentionGC{o: RetentionOptions{Stream: r.own.Stream(), Journal: c.roles.Journal, Backend: c.journals.backend, Intents: c.journals.backend, IntentDir: reclaimDirectory,
		Leases: o.Leases, Exclusive: r.own.Exclusive, WindowFrames: o.WindowFrames, ReleaseTimeout: o.ReleaseTimeout, Records: o.Records},
		self: c.self, repl: c.repl, sender: r.delivery.sender, src: r.own.OriginSource, generation: r.generation, checkpoints: c.transport.table.checkpoint, within: c.transport.table.within, found: c.transport.table.found, releases: r.release, room: c.releaseRoom(r), wrote: c.journals.frames.wrote}
	return nil
}

// releaseRoom asks once for the release of a trim, its intent and its anchor (write_floor.go),
// above what the releases of the other streams hold (trim_hold.go). Refused, the release waits
// for a later pass, and nothing else does. The caller holds the own stream's lock. The receiver
// writes nothing between the question and the end of the write either, else both could take the
// same room, that of the open slot.
func (c *CatchUp) releaseRoom(r *catchUpRound) func(gcTarget, func() error) error {
	return func(target gcTarget, write func() error) error {
		asked := func() error {
			room := c.roles.room.with(c.holdBut(target.stream))
			room.by = c.heldBy(target.stream)
			if err := room.release(context.Background()); err != nil {
				return err
			}
			return write()
		}
		if r.receiver == nil || target.copies != nil { // TrimCopy holds the receiver already
			return asked()
		}
		return r.receiver.Exclusive(asked)
	}
}

// reserve turns the reserve of own on, once in its lifetime: a second time would
// forget which checkpoints already used the room held for them.
func (c *CatchUp) reserve(ctx context.Context, a record.NormalAuthority, own *SharedJournal) error {
	err := own.Exclusive(ctx, func() error {
		if own.Reserve().Withheld > 0 { // never 0 while it is on
			return nil
		}
		return own.ReserveRelease(ctx, peersOf(a, c.self.Node))
	})
	if err != nil {
		return err
	}
	c.peersMu.Lock()
	c.reserved = own
	c.peersMu.Unlock()
	c.syncPeers() // an install may have come since a was read
	return nil
}

// syncPeers names the other nodes in S of the installed authority as the peers
// of the own stream, none installed as unknown, which refuses new work. It runs
// after every change of the installed authority, also between two rounds, when
// the roles may append already.
func (c *CatchUp) syncPeers() {
	c.peersMu.Lock()
	defer c.peersMu.Unlock()
	if c.reserved != nil {
		c.reserved.ExpectPeers(c.repl.installedPeers())
	}
}

func makeReclaimDirectory(ctx context.Context, b segment.Backend) error {
	if err := b.Mkdir(ctx, reclaimDirectory, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return b.SyncDir(ctx, ".")
}

// release reads a release frame from the own stream of an earlier lifetime.
func (r *catchUpRound) release(ctx context.Context, ref record.NormalRef) ([]byte, error) {
	for _, j := range r.earlier {
		if j.Stream() == ref.Stream {
			return j.Read(ctx, ref)
		}
	}
	return nil, fmt.Errorf("normalnode: no own journal %s is open", ref.Stream.Journal)
}

// targets are the round's streams, those that will not grow any more first.
func (r *catchUpRound) targets() []gcTarget {
	var out []gcTarget
	for _, j := range r.earlier {
		out = append(out, gcTarget{stream: j.Stream()})
	}
	if r.receiver != nil {
		for _, s := range r.receiver.Copies() {
			out = append(out, gcTarget{stream: s, copies: r.receiver})
		}
	}
	return append(out, gcTarget{stream: r.own.Stream()})
}

// trimAll runs one pass on every stream of the round. The round cannot end
// meanwhile, but an install cancels the pass in flight and the passes that
// follow refuse to run. A blocked pass cannot rule out a waiting release.
// Before counting a round, check the releases it could have missed.
func (c *CatchUp) trimAll(ctx context.Context) {
	c.trimming.Lock()
	defer c.trimming.Unlock()
	r := c.current()
	if r == nil || r.trims == nil {
		return
	}
	if r.unknown != nil {
		// A release needs all of this node's streams: one that is not open may
		// hold what forbids it.
		c.recordTrim(r.own.Stream(), gcPass{err: fmt.Errorf("retention needs every earlier journal: %w", r.unknown)})
		return
	}
	targets := r.targets()
	counted := true
	unchecked := make(map[record.OriginStream]bool)
	for _, target := range targets {
		if ctx.Err() != nil || c.trimsStopped() {
			return
		}
		p := r.trims.passOn(ctx, target)
		c.recordTrim(target.stream, p)
		if p.lookedAtStream() {
			continue
		}
		if p.err == nil && (!p.blockedUnknown() || target.copies != nil || target.stream == r.own.Stream()) {
			unchecked[target.stream] = true
		} else {
			counted = false
		}
	}
	if counted && len(unchecked) != 0 && c.hold().unknown {
		counted = !r.own.hasUnseenRelease(ctx, unchecked)
	}
	c.lookedRound(targets, counted && ctx.Err() == nil)
	if ctx.Err() == nil && !c.trimsStopped() {
		c.o.Report("journals of earlier authorities", record.UUID{}, c.removeEnded(ctx, r))
	}
}

// Releases for every target stand in the current own journal. Known pins
// and an empty trim decision can skip the release check too. When the
// current own pass is blocked, any release keeps the round uncounted.
// trimAll serializes releases and trims. Bound the cursor at the last verified
// frame so that unrelated appends cannot keep the look running.
func (j *SharedJournal) hasUnseenRelease(ctx context.Context, unchecked map[record.OriginStream]bool) bool {
	if broken, err := j.ErrWithin(ctx); broken != nil || err != nil {
		return true
	}
	last, err := j.LastFrame(ctx)
	if err != nil || last == nil {
		return err != nil
	}
	cursor, err := j.Cursor(ctx, nil)
	if err != nil {
		return true
	}
	for {
		raw, ref, err := cursor.Next(ctx)
		if err != nil {
			return true
		}
		if ref.Kind == record.NormalSourceReleaseKind {
			frame, err := record.DecodeNormal(raw)
			release, ok := frame.Payload.(record.SourceRelease)
			if err != nil || !ok || unchecked[j.Stream()] || unchecked[release.Stream] {
				return true
			}
		}
		if ref.Sequence >= last.Sequence {
			return ref != *last
		}
	}
}

func (c *CatchUp) runTrims(ctx context.Context) {
	every := c.o.Retention.Interval
	if every == 0 {
		every = defaultRetentionInterval
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.trimAll(ctx)
		}
	}
}

func (c *CatchUp) recordTrim(s record.OriginStream, p gcPass) {
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	o := c.trims[s]
	if o == nil {
		o = &RetentionObservation{}
		c.trims[s] = o
	}
	o.record(p)
	c.noteRelease(s, p)
	if p.stop != nil {
		c.stopped = p.stop
	}
}

// trimsStopped reports that an own stream failed. It stays closed until a
// restart, so nothing is trimmed before that either.
func (c *CatchUp) trimsStopped() bool {
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	return c.stopped != nil
}

// StreamRetention is the retention state of one stream this node holds.
type StreamRetention struct {
	Stream record.OriginStream
	RetentionObservation
}

// RetentionObservation returns the state of every stream that a pass looked at
// in this lifetime, in a stable order. It is empty without a lease holder.
func (c *CatchUp) RetentionObservation() []StreamRetention {
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	var out []StreamRetention
	for s, o := range c.trims {
		v := *o
		v.Blocked, v.Undischarged = slices.Clone(o.Blocked), slices.Clone(o.Undischarged)
		out = append(out, StreamRetention{Stream: s, RetentionObservation: v})
	}
	slices.SortFunc(out, func(a, b StreamRetention) int { return compareStreams(a.Stream, b.Stream) })
	return out
}

// runCopy is run for a copy of another node's stream. in is the evidence about
// this node's own streams, whose lag decides on the release frame.
func (t *gcTrim) runCopy(ctx context.Context, in delivery.Input, p *gcPass) error {
	rcv := t.target.copies
	ev, err := rcv.CopyEvidence(t.stream())
	if err != nil {
		return err
	}
	t.cleanup(ctx, ev.Source)
	if err := t.goesOn(ctx, in, ev.Source); err != nil {
		return err
	}
	if !t.releasable(ev) {
		return nil // spares a read of the whole copy
	}
	if in, err = t.copyInput(ctx, in, ev.Source); err != nil {
		return err
	}
	pin := retention.Pin{Category: retention.CategoryRecovery, Stream: t.stream(), From: ev.Checkpoint, ID: "own receiver checkpoint"}
	// With runs, B keeps what it released of A's own writes (run_partner_pin.go).
	kept, err := t.g.repl.partnerPins(ctx, t.stream(), lastOf(ev.Source))
	if err != nil {
		return err
	}
	last, err := t.certificatePin(ctx, ev.Source)
	if err != nil {
		return err
	}
	d, err := t.decide(ctx, in, ev.Source, slices.Concat([]retention.Pin{pin}, kept, last), p)
	if err != nil || d.through == 0 {
		return err
	}
	scan := t.scan(ctx)
	return t.g.o.Exclusive(ctx, func() error {
		t.g.clean = nil
		err := rcv.TrimCopy(ctx, t.stream(), func(src *segment.OriginSource, copies segment.Backend) (bool, error) {
			var err error
			cfg := t.config(src, copies, d, in.Replicas)
			cfg.Scan = scan
			p.trim, err = retention.Trim(ctx, cfg)
			return p.trim.Changed, err
		})
		if _, failed := rcv.CopyEvidence(t.stream()); p.trim.Changed && failed != nil {
			t.g.unsettled = true
		}
		p.stop = t.g.ownFailed(nil)
		return errors.Join(err, p.stop)
	})
}

// lastOf is the last frame that src holds.
func lastOf(src *segment.OriginSource) uint64 {
	if in := src.Instances(); len(in) > 0 {
		return in[len(in)-1].Last
	}
	return 0
}

// releasable reports whether any instance lies wholly below the frames that
// this node's own checkpoint and the closure checkpoint allow to go.
func (t *gcTrim) releasable(ev receiver.CopyEvidence) bool {
	if ev.Source.Remnant() {
		return true
	}
	i := slices.IndexFunc(t.m.Sources, func(c record.SourceCut) bool { return c.Stream == t.stream() })
	if i < 0 {
		return true // decide names it
	}
	return slices.ContainsFunc(append(ev.Source.LowerInstances(), ev.Source.Instances()...), func(in segment.OriginInstance) bool {
		return in.Sealed && in.Last < ev.Checkpoint && in.Last <= t.m.Sources[i].Through
	})
}

// copyInput adds the copy's frames and base and the checkpoints that the other
// replicas reported for its stream (standIn). A replica without one blocks the trim.
func (t *gcTrim) copyInput(ctx context.Context, in delivery.Input, src *segment.OriginSource) (delivery.Input, error) {
	if as := src.Anchors(); len(as) > 0 {
		top := as[len(as)-1]
		in.Bases = append(in.Bases, delivery.Base{Holder: t.g.self, Stream: t.stream(), First: top.First, LastHash: top.LastHash})
	}
	for _, l := range in.Replicas {
		frame, err := t.standIn(ctx, l, lastOf(src))
		if err != nil {
			return in, err
		}
		if frame == nil {
			continue
		}
		r, err := record.DecodeNormal(frame)
		if err != nil {
			return in, err
		}
		f, err := receiver.ValidateCheckpoint(r)
		if err != nil {
			return in, err
		}
		ref, err := record.NormalReference(frame)
		if err != nil {
			return in, err
		}
		in.Frames = append(in.Frames, delivery.Frame{Ref: ref, Bytes: int64(len(frame))})
		in.Checkpoints = append(in.Checkpoints, delivery.Checkpoint{Frame: ref, Frontier: f})
	}
	cur, err := src.Cursor(ctx, nil)
	if err != nil {
		return in, err
	}
	for {
		b, ref, err := cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return in, nil
		}
		if err != nil {
			return in, fmt.Errorf("retention: read the copy: %w", err)
		}
		in.Frames = append(in.Frames, delivery.Frame{Ref: ref, Bytes: int64(len(b))})
	}
}

// standIn is the checkpoint of the replica l that counts for the copy of this stream, which ends
// at end; nil when l reported none. If l has confirmed more than the copy holds, its newest one
// names a frame that this node cannot compare. Then the newest one within the copy counts: a
// node that is low on disk gets no more frames, and must trim all the same. The table has it
// (progress.go), or after a restart this node's copy of l's own stream, where it is a frame.
func (t *gcTrim) standIn(ctx context.Context, l record.Launch, end uint64) ([]byte, error) {
	newest := t.g.checkpoints(l, t.stream())
	if newest == nil {
		return nil, nil // nor does an older one count then
	}
	if older := t.g.within(l, t.stream(), end); older != nil {
		return older, nil
	}
	r, err := record.DecodeNormal(newest)
	if err != nil {
		return nil, err
	}
	if older := t.olderInCopy(ctx, l, r.Stream, end); older != nil {
		return older, nil
	}
	return newest, nil
}

// olderInCopy reads this node's copy of own, the stream of l that holds its checkpoints, for the
// newest one that l wrote about this stream and that ends at or below end. What a lifetime has
// confirmed only grows, so it stays true. It returns nil when the copy holds none or cannot be
// read: then the trim waits, as it did before.
func (t *gcTrim) olderInCopy(ctx context.Context, l record.Launch, own record.OriginStream, end uint64) []byte {
	if t.g.found == nil || t.target.copies == nil {
		return nil
	}
	src, err := t.target.copies.Copy(own)
	if err != nil {
		return nil
	}
	cur, err := src.Cursor(ctx, nil)
	if err != nil {
		return nil
	}
	var best olderCheckpoint
	for {
		b, ref, err := cur.Next(ctx)
		if err != nil {
			break // the end, or a copy that cannot be read: what was found before it is a frame of l all the same
		}
		if ref.Kind != record.NormalFrontierKind {
			continue
		}
		r, err := record.DecodeNormal(b)
		if err != nil || r.Creator != l {
			continue
		}
		if f, err := receiver.ValidateCheckpoint(r); err == nil && f.Stream == t.stream() && f.Durable <= end && f.Durable >= best.durable {
			best = olderCheckpoint{f.Durable, b}
		}
	}
	if best.durable == 0 {
		return nil
	}
	t.g.found(l, t.stream(), best)
	return best.frame
}
