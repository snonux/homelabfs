package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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
// A makes one start at a time, from the last one that it and B keep, and asks every other node of the authority for each,
// one behind the other. Each makes the same start from its own disk and answers with its digest. Once all have said
// A's digest, A notes that durably, and names it in its next questions, so the other nodes learn of it. If one node says
// another digest, A makes no more under this authority. What A does with the answers is in run_starts_voices.go.
//
// A trim below the agreed starts is in retention_start.go. No daemon turns that on.

const (
	// startFrames is how many frames A's own stream has to grow behind a start before A makes the next.
	// A slot has two to four of them there.
	startFrames = 512
	// startPause is the time after a try of A that gave no start, and that after which a node which
	// does not answer is reported. A node that could not make A's start waits up to that before it reads all again.
	startPause = time.Minute
	// roomPauses is how many such pauses a full view waits for a start, or for the room below one, before it says that there is none. A B
	// that works on a start says nothing, as one that is away, and on a busy machine it once took more than one pause for 60 slots.
	roomPauses = 5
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
	// ahead is the most bytes of A's own stream behind the last start that all nodes keep, aheadSlots the most slots, and stopSlots the
	// most before a run is refused; 0: startsAhead, slotsAhead and slotsStop. Only tests set them.
	ahead                 int64
	disk                  int64 // of all journals and copies on A's disk; 0: diskAhead
	aheadSlots, stopSlots uint64
	lateSlots             uint64 // 0: answersLate. Only tests set it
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

// patience: says is the time after which A reports what it waits for, and room that after which a full view expects no more room.
func (c *startsConfig) patience() (says, room time.Duration) {
	says = cmp.Or(c.pause, startPause)
	return says, roomPauses * says
}

// startRound is what one round of the catch-up knows of the starts.
type startRound struct {
	hash    record.Hash
	partner record.UUID // B
	answers bool        // A drops its answers below a start, and each node says before which slot it awaits none (NormalAuthority.NamesObjects)
	run     *resyncRun  // the latest one, or nil. Of the goroutine of the steps
	asks    *resyncRun  // of A: the latest questions to the nodes that are not B. As run
	next    time.Time   // no try of A before it. Of that goroutine too
	lack    uint64      // of makeStart: the latest slot that a try since the last start lacked frames of, or 0
	lacks   time.Time   // since when no try got further, or zero
	// failed is the start that the last try of a node that is not A failed at, and wait the time from there to next.
	failed record.Hash
	wait   time.Duration
	// retired is the slot of the last start below which A's view gave up what it had, again when
	// the next try is due, and broken a start that contradicts the view: then A makes no more. Of the
	// steps and of run, as lack.
	retired uint64
	again   time.Time
	keeps   time.Time // since when each try left something
	broken  error
	made    time.Time     // when A last tried to make one
	counted uint64        // of let, what A's Machine knows
	stuck   atomic.Bool   // no step to a start went well for long, or none can: a full view may expect no room
	holds   atomic.Bool   // nor may it then: for long nothing below the last start could go, or never can (retireBelow)
	stopAt  atomic.Uint64 // no run of A goes beyond this slot, 0: not known yet (RunGateConfig.StopAt)
	wanted  atomic.Uint64 // the slot at which a snapshot set waits for a start, 0: none did (run_snapshot.go)

	mu     sync.Mutex
	asked  *record.OrderStart     // at a node that is not A: what A last asked for
	voices map[record.UUID]*voice // at A: of each other node
	// dropped is the slot before which A's answers are gone. Of the steps.
	dropped uint64
	let     uint64 // B's roles hold no slot before it any more (OrderStartProven)
	// partnerBelow is the last Below of B, which can have come before B had a voice here.
	partnerBelow uint64
}

// driveStarts is a step's part. Its work runs beside the steps, one at a time, and at A the questions to the nodes that are not B.
func (c *CatchUp) driveStarts(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) {
	cfg := c.roles.runs.starts
	s := r.starts
	if c.self != a.Sequencer {
		if s.run != nil && !s.run.over() {
			return
		}
		if want := s.take(time.Now()); want != nil {
			c.runStart(ctx, r, func(ctx context.Context) error {
				err := c.proveStart(ctx, r, a, hash, *want)
				s.tried(want.Digest, err, cmp.Or(cfg.pause, startPause))
				return err
			})
		}
		return
	}
	c.stepStarts(ctx, r, a, hash)
}

// runStart runs work beside the steps until the end of the round. Only the goroutine of the steps calls it.
func (c *CatchUp) runStart(ctx context.Context, r *catchUpRound, work func(context.Context) error) {
	r.starts.run = beside(ctx, func(ctx context.Context) {
		if err := work(ctx); ctx.Err() == nil {
			c.o.Report("start of a recovery", record.UUID{}, err)
		}
	})
}

func beside(ctx context.Context, work func(context.Context)) *resyncRun {
	ctx, cancel := context.WithCancel(ctx)
	run := &resyncRun{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(run.done)
		defer cancel()
		work(ctx)
	}()
	return run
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

// makeStart is A's: the next start, from the last one that A and B keep.
func (c *CatchUp) makeStart(ctx context.Context, r *catchUpRound, a record.NormalAuthority) error {
	began := time.Now()
	_, patience := c.roles.runs.starts.patience()
	p, err := c.startProver(ctx, r, a)
	if err != nil {
		return r.starts.found(ctx, nil, err, began, patience)
	}
	base, _ := p.starts.Agreed()
	if last, _ := p.starts.Last(); last.Authority == r.starts.hash {
		base = last
	}
	_, short, err := p.make(ctx, a, base.Digest)
	if err == nil {
		r.starts.next = time.Time{} // the next one may be due already
	}
	return r.starts.found(ctx, short, err, began, patience)
}

// found takes what a try of A that began at now gave. A full view waits on until no try got further for patience: the copies of a node
// that is back, or a busy disk, can take longer than the second between two tries. Further is a later slot that frames are missing of.
// A try that failed in another way changes nothing of that, and one that the end of the round cut off says nothing.
func (s *startRound) found(ctx context.Context, short, err error, now time.Time, patience time.Duration) error {
	var at lacking
	again := false
	switch {
	case err != nil && ctx.Err() != nil:
		return err
	case err != nil && !errors.Is(err, startproof.ErrNoPlace):
	case err != nil && errors.As(short, &at):
		if again = s.lack > 0 && at.slot <= s.lack; !again {
			s.lacks = time.Time{}
		}
		s.lack = max(s.lack, at.slot)
	default: // a start, or a transaction is open, or a volume has no slot yet
		s.lack, s.lacks = 0, time.Time{}
		s.stuck.Store(false)
		return nil
	}
	if s.lacks.IsZero() {
		s.lacks = now
	}
	s.stuck.Store(now.Sub(s.lacks) >= patience)
	switch {
	case at.slot == 0:
		return err
	case !again:
		return nil // the slot is not over, or a copy is a little behind
	}
	return fmt.Errorf("no start for want of frames on this disk, and none at the last try: %w", short)
}

// proveStart is every other node's: the start that A asks for, from this disk, and the answer.
func (c *CatchUp) proveStart(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash, want record.OrderStart) error {
	p, err := c.startProver(ctx, r, a)
	if err != nil {
		return err
	}
	if want.Agreed != nil {
		if err := p.starts.Agree(ctx, *want.Agreed); errors.Is(err, keepstore.ErrNotKept) {
			return fmt.Errorf("WAITING(start): A says that every node keeps start %x, and this one does not: %w", want.Agreed[:4], fsapi.Unavailable)
		} else if err != nil {
			return err
		}
		if err := c.roles.runs.starts.dropOld(ctx, hash); err != nil {
			return err
		}
	}
	m := madeStart{Authority: hash, Serial: want.Serial, Digest: want.Digest}
	if want.Base != nil {
		m.Base = *want.Base
	}
	own, err := p.prove(ctx, a, m)
	if err != nil && (own == (record.Hash{}) || own == want.Digest) {
		return err // A's own digest would say that the start is kept
	}
	answer := record.OrderStartProven{Serial: want.Serial, Digest: own, Agreed: want.Agreed}
	if err == nil {
		if answer.Below, err = c.forgetBelow(hash, own); err != nil {
			return err
		}
		if answered := c.answeredBelow(hash, want.Serial); a.NamesObjects() && (c.self != a.OwnerPartner || answered < answer.Below) {
			answer.Below = answered
		}
	}
	return errors.Join(err, c.transport.carrier.controlTo(ctx, a.Sequencer, answer))
}

// forgetBelow lets B's roles forget what lies below the start digest, which this node proved and A keeps too. What they held of
// that is on both disks then, and a recovery that begins before the start takes it from B's (diskCopies.proven).
// below is the start's slot at B, and zero elsewhere.
func (c *CatchUp) forgetBelow(hash, digest record.Hash) (below uint64, err error) {
	at, ok, err := c.roles.runs.starts.store.Kept(digest)
	if err != nil || !ok || at.Authority != hash {
		return 0, err
	}
	mine, err := c.repl.partnerForget(hash, at)
	if !mine || err != nil {
		return 0, err
	}
	return at.Serial, nil
}

// answeredBelow is before which slot, serial at the most, no call of this node's origin awaits an answer. serial is that of a start that
// this node keeps, so each slot before it is over. Zero where there is no origin yet: a first session with A makes it.
func (c *CatchUp) answeredBelow(hash record.Hash, serial uint64) uint64 {
	o, err := c.repl.Origin()
	if err != nil {
		return 0
	}
	return o.AnsweredBelow(hash, serial)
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
			s.partnerBelow = max(s.partnerBelow, p.Below)
			s.let = max(s.let, p.Below)
			if v := s.voices[from]; s.answers && v != nil && p.Below > 0 && p.Serial == v.asked.Serial && p.Digest == v.asked.Digest {
				s.let = max(s.let, p.Serial) // its roles let go before it answers with A's digest (proveStart), and Below waits for its origin too
			}
		}
		if v := s.voices[from]; v != nil {
			v.below = max(v.below, p.Below)
			v.heard(p)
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
	p.frames = func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start, through uint64) (streamFrames, error) {
		return r.framesOf(ctx, a, r.starts.hash, start, cmp.Or(runs.starts.bytes, startBytes), through)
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
// through is that of framesBehind.
func (r *catchUpRound) framesOf(ctx context.Context, a record.NormalAuthority, hash record.Hash, start *origintxn.Start, limit int, through uint64) (out streamFrames, err error) {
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
		frames, end, upTo, err := framesBehind(ctx, src, hash, start.At(stream), below, limit, through)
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
//
// through is the slot of a start that A made already, and the reader stops at the first frame of a later one: a node that was
// away would else read all that came since for each start on its way back. That is a bound like the other. Nothing that the start
// is made of lies behind it, as every frame that its slots name was written before A granted the next slot (origintxn.PrefixAt). The stream of a node that writes nothing
// names no slot, so it is read to its end, which is little. 0: no such bound.
func framesBehind(ctx context.Context, src *segment.OriginSource, hash record.Hash, at *record.NormalRef, below uint64, limit int, through uint64) (frames [][]byte, end, upTo uint64, err error) {
	size, last, highest := 0, uint64(0), map[record.Hash]uint64{}
	take := func(raw []byte, ref record.NormalRef) (bool, error) {
		if err := raise(highest, raw); err != nil {
			return false, err
		}
		if size += len(raw); end == 0 && (size > limit || through > 0 && highest[hash] > through) {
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
