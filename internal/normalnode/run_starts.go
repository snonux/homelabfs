package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
)

// What joins the nodes for the starts of a recovery inside the authority that runs
// (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 15). Only runsConfig.starts turns it on
// (run_key.go). It is a part of the catch-up, whose copies it reads.
//
// A makes one start at a time, from the last one that all nodes keep, and asks every other node of the authority for
// it. Each makes the same start from its own disk and answers with its digest. Once all have said
// A's digest, A notes that durably, and only then does it make the next one. That one names it as its base, and so the
// other nodes learn of it. If one node says another digest, A makes no more under this authority.
//
// A trim below the agreed starts is in retention_start.go. No daemon turns that on.

const (
	// startFrames is how many frames A's own stream has to grow behind a start before A makes the next.
	// A slot has two to four of them there.
	startFrames = 512
	// startPause is the time after a try of A that gave no start, and that after which a node which
	// does not answer is reported. A node that could not make A's start waits up to that before it reads all again.
	startPause = time.Minute
	// startRetry is the first such wait of a node. Each is twice the one before: a copy is often only a little behind.
	startRetry = time.Second
	// startBytes bounds what a node reads of one stream for one start. All of it is in RAM. It is the same on
	// every node, or one could lack what A had.
	startBytes = 32 << 20
)

// startsConfig are the starts of one node.
type startsConfig struct {
	store *keepstore.Starts
	// takeovers has what the authority began from. Nil: only the first authority of a closure
	// gets starts.
	takeovers takeoverLoader
	// frames, pause and bytes are startFrames, startPause and startBytes if they are zero. Only tests set them.
	frames uint64
	pause  time.Duration
	bytes  int
	// old is this node's own store of takeovers (keepstore.Takeovers). Nil: what is over stays there.
	old interface {
		DropOld(ctx context.Context, successor record.Hash) error
	}
	round atomic.Pointer[startRound] // of the present round of the catch-up, for roomBelowStarts
}

// trimsBelowStarts: what lets a frame go is an agreed start, which lets A's memory role and its view
// go on too (beyondStart, retireBelow). So a trim need not wait for them.
func (r *runsConfig) trimsBelowStarts(o *CatchUpRetention) bool {
	_, below := o.Leases.(*startLeaser)
	return below && r != nil && r.starts != nil
}

// setStarts makes s what the carrier and A's view ask.
func (c *CatchUp) setStarts(s *startRound) {
	c.starts.Store(s)
	if c.roles.runs != nil && c.roles.runs.starts != nil {
		c.roles.runs.starts.round.Store(s)
	}
}

// dropOld removes the starts and the evidence of takeovers that nobody asks for any more, once this node noted that all
// agree on a start of the authority hash (docs/spec/Transactions/13-what-goes-behind-a-start.md).
func (c *startsConfig) dropOld(ctx context.Context, hash record.Hash) error {
	if at, ok := c.store.Agreed(); !ok || at.Authority != hash {
		return nil
	}
	err := c.store.DropOld(ctx)
	if c.old != nil {
		err = errors.Join(err, c.old.DropOld(ctx, hash))
	}
	if err != nil {
		return fmt.Errorf("the removal of old starts: %w", err)
	}
	return nil
}

// startRound is what one round of the catch-up knows of the starts.
type startRound struct {
	hash    record.Hash
	partner record.UUID // B
	run     *resyncRun  // the latest one, or nil. Of the goroutine of the steps
	next    time.Time   // no try of A before it. Of that goroutine too
	lack    string      // of makeStart: what the last try found missing
	// failed is the start that the last try of a node that is not A failed at, and wait the time from there to next.
	failed record.Hash
	wait   time.Duration
	// retired is the slot of the last agreed start below which A's view gave up what it had, again when
	// the next try is due, and broken a start that contradicts the view: then A makes no more. Of the
	// steps and of run, as lack.
	retired uint64
	again   time.Time
	keeps   time.Time // since when each try left something
	broken  error
	made    time.Time   // when A last tried to make one
	told    time.Time   // when A last told B that all agree on the newest one
	counted uint64      // of let, what A's Machine knows
	stuck   atomic.Bool // the last step to a start, or below one, failed: a full view may expect no room

	mu      sync.Mutex
	asked   *record.OrderStart          // at a node that is not A: what A last asked for
	pending keepstore.KeptStart         // at A: the start that not every node has answered
	since   time.Time                   // when it began to ask for it
	answers map[record.UUID]record.Hash // what each node said of it
	let     uint64                      // B's roles hold no slot before it any more (OrderStartProven.Below)
}

// driveStarts is a step's part. Its work runs beside the steps, one at a time.
func (c *CatchUp) driveStarts(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) {
	cfg := c.roles.runs.starts
	s := r.starts
	if c.self == a.Sequencer {
		if err := c.partnerLet(ctx, s, a); err != nil {
			c.o.Report("start of a recovery", record.UUID{}, err)
		}
	}
	if s.run != nil && !s.run.over() {
		return
	}
	if c.self != a.Sequencer {
		if want := s.take(time.Now()); want != nil {
			c.runStart(ctx, r, func(ctx context.Context) error {
				err := c.proveStart(ctx, r, a, hash, *want)
				s.tried(want.Digest, err, cmp.Or(cfg.pause, startPause))
				return err
			})
		}
		return
	}
	if s.broken != nil {
		c.o.Report("start of a recovery", record.UUID{}, s.broken)
		return
	}
	last, _ := cfg.store.Last()
	agreed, _ := cfg.store.Agreed()
	if s.retireDue(agreed, hash, time.Now()) {
		c.runStart(ctx, r, func(ctx context.Context) error { return c.retireBelow(ctx, r, agreed) })
		return
	}
	if last.Authority == hash && agreed.Digest != last.Digest {
		c.runStart(ctx, r, func(ctx context.Context) error { return c.askForStart(ctx, r, a, last) })
		return
	}
	now, crowded := time.Now(), c.crowded(last, hash)
	if (!now.Before(s.next) || crowded && now.Sub(s.made) >= startRetry) && (crowded || c.startDue(r, last, hash)) {
		s.made, s.next = now, now.Add(cmp.Or(cfg.pause, startPause))
		c.runStart(ctx, r, func(ctx context.Context) error { return c.makeStart(ctx, r, a) })
	}
}

// runStart runs work beside the steps until the end of the round. Only the goroutine of the steps calls it.
func (c *CatchUp) runStart(ctx context.Context, r *catchUpRound, work func(context.Context) error) {
	ctx, cancel := context.WithCancel(ctx)
	run := &resyncRun{cancel: cancel, done: make(chan struct{})}
	r.starts.run = run
	go func() {
		defer close(run.done)
		defer cancel()
		if err := work(ctx); ctx.Err() == nil {
			c.o.Report("start of a recovery", record.UUID{}, err)
		}
	}()
}

// startDue: A's own stream has grown enough since the start last, or since its beginning.
func (c *CatchUp) startDue(r *catchUpRound, last keepstore.KeptStart, hash record.Hash) bool {
	covered := uint64(0)
	if at := last.At(r.own.Stream()); at != nil && last.Authority == hash {
		covered = at.Sequence
	}
	return lastOf(r.own.OriginSource) >= covered+cmp.Or(c.roles.runs.starts.frames, startFrames)
}

// crowded: A's view, or the room for phases at B, is half full, and there is something behind the start last. So the
// next one is due, however little A's stream has grown: without it A refuses every write, or transaction, in the end.
func (c *CatchUp) crowded(last keepstore.KeptStart, hash record.Hash) bool {
	cl, err := c.repl.roles.closureFor(hash)
	if err != nil || cl.trust == nil {
		return false
	}
	if at := cl.runs.gate.tight.Load(); at != 0 && (last.Authority != hash || at > last.Serial) {
		return true
	}
	if !cl.view.HalfFull() {
		return false
	}
	newest, ok := cl.published.Newest()
	return ok && (last.Authority != hash || newest.Slot.Serial > last.Serial)
}

// makeStart is A's: the next start, from the last one that all nodes keep.
func (c *CatchUp) makeStart(ctx context.Context, r *catchUpRound, a record.NormalAuthority) error {
	p, err := c.startProver(ctx, r, a)
	if err != nil {
		return err
	}
	base, _ := p.starts.Agreed()
	_, short, err := p.make(ctx, a, base.Digest)
	before := r.starts.lack
	r.starts.lack = ""
	if err == nil {
		r.starts.next = time.Time{} // the next one may be due already
	}
	if !errors.Is(err, startproof.ErrNoPlace) {
		r.starts.stuck.Store(err != nil)
		return err
	}
	if short == nil {
		return nil // a transaction is open, or a volume has no slot yet
	}
	if r.starts.lack = short.Error(); r.starts.lack != before {
		return nil // the slot is not over, or a copy is a little behind
	}
	r.starts.stuck.Store(true)
	return fmt.Errorf("no start for want of frames on this disk, and none at the last try: %w", short)
}

// proveStart is every other node's: the start that A asks for, from this disk, and the answer.
func (c *CatchUp) proveStart(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash, want record.OrderStart) error {
	p, err := c.startProver(ctx, r, a)
	if err != nil {
		return err
	}
	m := madeStart{Authority: hash, Serial: want.Serial, Digest: want.Digest}
	if want.Base != nil {
		m.Base = *want.Base
		if err := p.starts.Agree(ctx, m.Base); errors.Is(err, keepstore.ErrNotKept) {
			return fmt.Errorf("WAITING(start): A says that every node keeps start %x, and this one does not: %w", m.Base[:4], fsapi.Unavailable)
		} else if err != nil {
			return err
		}
		if err := c.roles.runs.starts.dropOld(ctx, hash); err != nil {
			return err
		}
	}
	below, err := c.forgetBelow(hash)
	if err != nil {
		return err
	}
	if m.Base == want.Digest { // it is kept here, or Agree had refused it
		return c.transport.carrier.controlTo(ctx, a.Sequencer, record.OrderStartProven{Serial: want.Serial, Digest: want.Digest, Below: below})
	}
	own, err := p.prove(ctx, a, m)
	if err != nil && (own == (record.Hash{}) || own == want.Digest) {
		return err // A's own digest would say that the start is kept
	}
	return errors.Join(err, c.transport.carrier.controlTo(ctx, a.Sequencer, record.OrderStartProven{Serial: want.Serial, Digest: own, Below: below}))
}

// forgetBelow lets B's roles forget what lies below the start of which this node noted that all agree. below is that
// start's slot at B, and zero elsewhere.
func (c *CatchUp) forgetBelow(hash record.Hash) (below uint64, err error) {
	at, ok := c.roles.runs.starts.store.Agreed()
	if !ok || at.Authority != hash {
		return 0, nil
	}
	mine, err := c.repl.partnerForget(hash, at.Serial)
	if !mine || err != nil {
		return 0, err
	}
	return at.Serial, nil
}

// partnerLet is A's: it tells B that all agree on the newest start, until B says that it let go what lies below, and then
// that room is free again (RunGate). The question for the next start would tell B too, but there may never be one: the
// next one can wait for just this room.
func (c *CatchUp) partnerLet(ctx context.Context, s *startRound, a record.NormalAuthority) error {
	agreed, ok := c.roles.runs.starts.store.Agreed()
	if !ok || agreed.Authority != s.hash {
		return nil
	}
	s.mu.Lock()
	let := min(s.let, agreed.Serial) // of more A knows nothing
	s.mu.Unlock()
	if let > s.counted {
		cl, err := c.repl.roles.closureFor(s.hash)
		if err != nil {
			return err
		}
		if err := cl.serial.Sequence(ctx, func(context.Context) error {
			cl.machine.PartnerForgot(let)
			return nil
		}); err != nil {
			return err
		}
		s.counted = let
	}
	if last, _ := c.roles.runs.starts.store.Last(); let == agreed.Serial || last.Digest != agreed.Digest || time.Since(s.told) < startRetry {
		return nil
	}
	s.told = time.Now()
	// An error is no news: B is away, and all that A does without B waits and says so.
	_ = c.transport.carrier.controlTo(ctx, a.OwnerPartner, record.OrderStart{Serial: agreed.Serial, Base: &agreed.Digest, Digest: agreed.Digest})
	return nil
}

// askForStart asks every other node of a for the start last until each has answered, and notes that all agree. A
// question is not acknowledged, so each step asks those again that did not answer.
func (c *CatchUp) askForStart(ctx context.Context, r *catchUpRound, a record.NormalAuthority, last keepstore.KeptStart) error {
	cfg, s := c.roles.runs.starts, r.starts
	answers := s.answered(last)
	var silent []record.UUID
	for _, node := range a.Admitted {
		if node == c.self.Node {
			continue
		}
		if own, ok := answers[node]; !ok {
			silent = append(silent, node)
		} else if own != last.Digest {
			s.stuck.Store(true)
			c.o.Report("start of a recovery", node, madeStart{Authority: last.Authority, Serial: last.Serial, Digest: last.Digest}.differs(own))
			return nil // for as long as this authority lasts
		} else {
			c.o.Report("start of a recovery", node, nil)
		}
	}
	if len(silent) == 0 {
		if err := cfg.store.Agree(ctx, last.Digest); err != nil {
			return err
		}
		return cfg.dropOld(ctx, last.Authority)
	}
	ask := record.OrderStart{Serial: last.Serial, Digest: last.Digest}
	if last.Predecessor != (record.Hash{}) {
		ask.Base = &last.Predecessor
	}
	late := time.Since(s.since) > cmp.Or(cfg.pause, startPause)
	if late {
		s.stuck.Store(true) // until a start gives room (retireBelow)
	}
	for _, node := range silent {
		err := fmt.Errorf("%w: no session", ErrNotReady)
		if l, ok := c.repl.auth.Expected(node); ok {
			err = c.transport.carrier.controlTo(ctx, l, ask)
		}
		if late {
			c.o.Report("start of a recovery", node, errors.Join(fmt.Errorf("WAITING(start): the node has not made the start at slot %d yet, so no later one is made", last.Serial), err))
		}
	}
	return nil
}

// answered are the answers to the start last, by node. A new start has none yet.
func (s *startRound) answered(last keepstore.KeptStart) map[record.UUID]record.Hash {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending.Digest != last.Digest {
		s.pending, s.since, s.answers = last, time.Now(), map[record.UUID]record.Hash{}
	}
	return maps.Clone(s.answers)
}

// take is what A asked for last, once. What failed before is not due until next.
func (s *startRound) take(now time.Time) *record.OrderStart {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := s.asked
	if want == nil || want.Digest == s.failed && now.Before(s.next) {
		return nil
	}
	s.asked = nil
	return want
}

// tried sets when the start digest may be tried again, if it failed.
func (s *startRound) tried(digest record.Hash, err error, longest time.Duration) {
	switch {
	case err == nil:
		s.failed, s.wait = record.Hash{}, 0
		return
	case s.failed == digest:
		s.wait *= 2
	default:
		s.failed, s.wait = digest, startRetry
	}
	s.wait = min(s.wait, longest)
	s.next = time.Now().Add(s.wait)
}

// heardStart takes a question of A or an answer to it. The Authorizer has bound it to the installed authority and
// to A. It runs on the carrier's worker, so it takes a leaf lock alone. What comes without a round is dropped: A asks
// again.
func (c *CatchUp) heardStart(from record.UUID, authority record.Hash, payload any) {
	s := c.starts.Load()
	if s == nil || s.hash != authority {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch p := payload.(type) {
	case record.OrderStart:
		s.asked = &p
	case record.OrderStartProven:
		if from == s.partner { // what another node says of B's roles would free room that B does not have
			s.let = max(s.let, p.Below)
		}
		if _, said := s.answers[from]; !said && s.answers != nil && p.Serial == s.pending.Serial {
			s.answers[from] = p.Digest // the first word stands
		}
	}
}

// startProver is made for each start. The first baseline is that of the oldest authority.
func (c *CatchUp) startProver(ctx context.Context, r *catchUpRound, a record.NormalAuthority) (*startProver, error) {
	runs, first := c.roles.runs, a
	p := &startProver{takeovers: runs.starts.takeovers, starts: runs.starts.store}
	if p.takeovers == nil {
		p.takeovers = noTakeovers{}
	}
	t, ok, err := p.takeovers.Load(ctx, r.starts.hash)
	if err != nil {
		return nil, differs(err)
	}
	if ok && len(t.Predecessors) > 0 {
		first = t.Predecessors[0]
	}
	at, _ := p.starts.Agreed()
	if ok && t.Start != (record.Hash{}) && at.Authority != r.starts.hash { // else all agree on a later one, and this one may be removed
		// It was agreed, or the recovery had not begun there. This node may not have heard that yet, and what lies between
		// the start that it knows and this one may be trimmed everywhere.
		if err := p.starts.Agree(ctx, t.Start); errors.Is(err, keepstore.ErrNotKept) {
			return nil, fmt.Errorf("WAITING(start): this authority began at start %x, and this node does not keep it: %w", t.Start[:4], fsapi.Unavailable)
		} else if err != nil {
			return nil, err
		}
	}
	image, limits, baseline, err := c.repl.roles.captured(ctx, first)
	if err != nil {
		return nil, err
	}
	p.first = fsservice.TransactionRecovery{Evidence: origintxn.RecoverInput{Baseline: baseline, OwnWrites: runs.ownWrites, OthersWrites: runs.othersWrites},
		Images: []storage.Snapshot{image}, Limits: limits, MaxBytes: c.roles.Limits.WithDefaults().MaxSnapshotBytes, WithoutReceipts: c.roles.Limits.Ledger > 0}
	p.frames = func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start) (streamFrames, error) {
		return r.framesOf(ctx, a, r.starts.hash, start, cmp.Or(runs.starts.bytes, startBytes))
	}
	return p, nil
}

// noTakeovers is a node to which nobody hands what a takeover began from.
type noTakeovers struct{}

func (noTakeovers) Load(context.Context, record.Hash) (t origintxn.Takeover, ok bool, err error) {
	return t, false, nil
}

// framesOf reads the streams of a that this node has, its own ones and its copies, each from the
// frame at the cut of start on, and up to limit bytes of each. All that a source hands out is
// durable here. The bound falls at the same frame on every node, since the streams are the same.
func (r *catchUpRound) framesOf(ctx context.Context, a record.NormalAuthority, hash record.Hash, start *origintxn.Start, limit int) (out streamFrames, err error) {
	if r.unknown != nil {
		return out, fmt.Errorf("not every earlier journal of this node is known: %w", r.unknown)
	}
	if r.receiver == nil {
		return out, fmt.Errorf("this node keeps no copies of the volume: %w", fsapi.Unsupported)
	}
	for _, node := range a.Admitted {
		out.journals = append(out.journals, origintxn.Journal{Node: node})
	}
	read := func(stream record.OriginStream, src *segment.OriginSource) error {
		i := slices.IndexFunc(out.journals, func(j origintxn.Journal) bool { return j.Node == stream.Origin })
		if i < 0 || !under(a, stream) {
			return nil
		}
		below := uint64(0)
		if start != nil && start.Checkpoint.Manifest.Authority == hash {
			below = start.Checkpoint.Manifest.Cut.Slot.Serial
		}
		frames, end, upTo, err := framesBehind(ctx, src, hash, start.At(stream), below, limit)
		if err != nil {
			return fmt.Errorf("journal %s of node %s: %w", stream.Journal, stream.Origin, err)
		}
		out.journals[i].Frames = append(out.journals[i].Frames, frames...)
		if end > 0 {
			if out.ends == nil {
				out.ends, out.upTo = map[record.OriginStream]uint64{}, upTo
			}
			out.ends[stream], out.upTo = end, min(out.upTo, upTo)
		}
		return nil
	}
	for _, j := range append([]*SharedJournal{r.own}, r.earlier...) {
		if err := read(j.Stream(), j.OriginSource); err != nil {
			return out, err
		}
	}
	for _, s := range r.receiver.Copies() {
		if !under(a, s) {
			continue
		}
		src, err := r.receiver.Copy(s)
		if err != nil {
			return out, fmt.Errorf("the copy of journal %s of node %s: %w: %w", s.Journal, s.Origin, fsapi.Unavailable, err)
		}
		if err := read(s, src); err != nil {
			return out, err
		}
	}
	return out, nil
}

// framesBehind are the frames of one stream from the frame at on, that one included, or from its first one if at is
// nil. end is zero if these are all. Else they would pass limit, and end is the last one that is here. Then
// all of the stream's frames of the slots up to upTo are among them: a stream goes from slot to slot, and the
// last slot that it speaks of may be cut. The checkpoints of the copies name no slot, and a node that writes nothing
// itself has only those. So the stream is read on, and not kept, up to a slot behind below.
func framesBehind(ctx context.Context, src *segment.OriginSource, hash record.Hash, at *record.NormalRef, below uint64, limit int) (frames [][]byte, end, upTo uint64, err error) {
	size, last, highest := 0, uint64(0), map[record.Hash]uint64{}
	take := func(raw []byte, ref record.NormalRef) (bool, error) {
		if err := raise(highest, raw); err != nil {
			return false, err
		}
		if size += len(raw); end == 0 && size > limit {
			end = max(last, 1)
		}
		if end > 0 {
			return highest[hash] <= below, nil
		}
		frames, last = append(frames, raw), ref.Sequence
		return true, nil
	}
	if at != nil {
		raw, err := src.Read(ctx, *at)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("the frame at the cut of the last start: %w: %w", fsapi.Unavailable, err)
		}
		if _, err := take(raw, *at); err != nil {
			return nil, 0, 0, err
		}
	}
	err = eachFrameBehind(ctx, src, at, take)
	if errors.Is(err, segment.ErrReleased) {
		err = fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	}
	if upTo = math.MaxUint64; highest[hash] > below {
		upTo = highest[hash] - 1
	}
	return frames, end, upTo, err
}
