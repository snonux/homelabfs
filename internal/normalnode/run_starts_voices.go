package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
)

// What A does with the answers to its starts (docs/spec/Transactions/18-one-node-away.md). Two things are told apart:
//
//   - A and B keep a start. Then A makes the next one, its view gives up what lies below, and B's roles forget it: both
//     disks have every frame of it, and each has the proof of what those frames say.
//   - All nodes keep it. Then A notes it (Agree). Only that lets anything on a disk go, and only there does a recovery begin.
//
// So a node that is away holds the disks and not the memory, up to a bound (startsAhead). When it is back it proves all that it
// missed, one start behind the other.

// startsAhead bounds what A's own stream may have behind the last start that all nodes keep. B keeps its copy of it from there
// on, whose bound is partnerPinDefault, and a recovery has to read it. It is less than that bound, so that A
// stops with an answer to the client, and not B with an open slot.
const startsAhead = partnerPinDefault / 4 * 3

// diskAhead bounds what all journals and copies on A's disk may have behind it. A takeover makes a report of all that a disk has, up to
// record.MaxReportWork, and without the third node nothing of this is trimmed. The rest is for what a trim leaves below the
// start (JournalRoll) or has yet to take, and for what the writes add that the view still takes.
const diskAhead = record.MaxReportWork / 2

// slotsAhead bounds the slots of it. The takeover that goes on without the third node begins at that start, and takes planSlots.
const slotsAhead = (planSlots - planSlotsLeft) / 4 * 3

// slotsStop ends the runs. Behind slotsAhead no start gives A's view room any more, and that ends the writes; but a transaction without an effect
// takes slots and no room there. A last start can be maxStartSlots beyond slotsAhead, and the writes that a view still takes come behind it.
const slotsStop = planSlots - planSlotsLeft - 384

// voice is what A knows of the starts of one other node.
type voice struct {
	at    uint64              // the slot of the last start that it keeps; it has those before too
	noted record.Hash         // the start that A named as agreed in the last question that it answered
	asked keepstore.KeptStart // the one that A asks for
	named record.Hash         // the agreed one that this question names
	since time.Time           // since when A asks for that and names this
	told  time.Time           // when A asked last
	said  *record.Hash        // what it said of it. The first word stands
	below uint64              // it needs nothing of a slot before this one any more (OrderStartProven.Below)
}

func (v *voice) heard(p record.OrderStartProven) {
	if p.Serial != v.asked.Serial {
		return
	}
	if v.said == nil {
		v.said = &p.Digest
	}
	if *v.said != v.asked.Digest || p.Digest != v.asked.Digest {
		return
	}
	v.at = max(v.at, v.asked.Serial)
	if p.Agreed != nil {
		v.noted = *p.Agreed
	}
}

// differs: it found another start than A.
func (v *voice) differs() bool { return v.said != nil && *v.said != v.asked.Digest }

// startState is what one step of A goes by.
type startState struct {
	kept   []keepstore.KeptStart // of this authority, oldest first
	agreed keepstore.KeptStart   // of any authority, or zero
}

func (x startState) last() keepstore.KeptStart {
	if len(x.kept) == 0 {
		return keepstore.KeptStart{}
	}
	return x.kept[len(x.kept)-1]
}

// agreedIn is the slot of the agreed start in the authority hash, or zero.
func (x startState) agreedIn(hash record.Hash) uint64 {
	if x.agreed.Authority != hash {
		return 0
	}
	return x.agreed.Serial
}

// upTo is the last start at or before serial, or zero.
func (x startState) upTo(serial uint64) (at keepstore.KeptStart) {
	for _, k := range x.kept {
		if k.Serial <= serial {
			at = k
		}
	}
	return at
}

func (c *CatchUp) startState(hash record.Hash) (x startState, err error) {
	store := c.roles.runs.starts.store
	if x.kept, err = store.KeptIn(hash); err != nil {
		return x, err
	}
	x.agreed, _ = store.Agreed()
	return x, nil
}

// voiceOf is under s.mu.
func (s *startRound) voiceOf(node record.UUID, x startState) *voice {
	if s.voices == nil {
		s.voices = map[record.UUID]*voice{}
	}
	v := s.voices[node]
	if v == nil {
		v = &voice{}
		s.voices[node] = v
	}
	if x.agreed.Authority == s.hash {
		v.at = max(v.at, x.agreed.Serial)
	}
	return v
}

// question is what A asks node for now, nil for nothing, and for how long node has left that question unanswered, if it lacks a start. It is
// the start behind the last one that the node has. If it has yet to say that it noted the agreed one, A asks for the last one that it has
// again: that needs no frame, and B may get the frames of the next one only once its pin goes by what all agree on after this word.
// If it has all, A tells it of the agreed one (or B of what it may forget) with the newest start again.
func (s *startRound) question(node record.UUID, x startState, now time.Time) (ask *record.OrderStart, owes time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.voiceOf(node, x)
	if v.differs() || len(x.kept) == 0 {
		return nil, 0
	}
	i, owing := slices.IndexFunc(x.kept, func(k keepstore.KeptStart) bool { return k.Serial > v.at }), false
	if i < 0 {
		i = len(x.kept) - 1
		if v.noted == x.agreed.Digest && (node != s.partner && !s.answers || s.belowOf(node, v) >= x.kept[i].Serial) || now.Sub(v.told) < startRetry {
			return nil, 0
		}
	} else {
		if has := slices.IndexFunc(x.kept, func(k keepstore.KeptStart) bool { return k.Serial == v.at }); has >= 0 && v.noted != x.agreed.Digest {
			i = has
		}
		owing = true
	}
	k := x.kept[i]
	if v.asked.Digest != k.Digest {
		v.asked, v.since, v.said = k, now, nil
	} else if v.named != x.agreed.Digest { // it answered this one, perhaps long ago, and now A asks for its note
		v.since = now
	}
	if v.named = x.agreed.Digest; owing {
		owes = now.Sub(v.since)
	}
	v.told = now
	ask = &record.OrderStart{Serial: k.Serial, Digest: k.Digest}
	if k.Predecessor != (record.Hash{}) {
		ask.Base = &k.Predecessor
	}
	if x.agreed.Digest != (record.Hash{}) {
		ask.Agreed = &x.agreed.Digest
	}
	return ask, owes
}

// belowOf is the last Below of node, whose voice is v. Under s.mu.
func (s *startRound) belowOf(node record.UUID, v *voice) uint64 {
	if node != s.partner {
		return v.below
	}
	return max(v.below, s.partnerBelow)
}

// answered is before which slot, limit at the most, no node of a but A itself awaits an answer of A any more, and the
// node that it waits for, if it is less than limit.
func (s *startRound) answered(a record.NormalAuthority, limit uint64) (floor uint64, waits record.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, node := range a.Admitted {
		if node == a.Sequencer.Node {
			continue
		}
		v := s.voices[node]
		if v == nil {
			return 0, node
		}
		if below := s.belowOf(node, v); below < limit {
			limit, waits = below, node
		}
	}
	return limit, waits
}

// answersLate is how many slots A keeps the answers of for one node before it says so. A node that is away ends the writing soon behind it
// (slotsAhead); one that is there and still awaits an answer would end it when the table is full.
const answersLate = slotsAhead

// dropAnswers is A's: its table forgets the slots before the last start below which its view gave up what it had, as far as
// every origin has the answers of them (docs/spec/Transactions/23-no-end-of-the-ledger.md, item 5). The view counts what is left.
// Only the goroutine of the steps calls it, while no work runs beside them.
func (c *CatchUp) dropAnswers(ctx context.Context, s *startRound, a record.NormalAuthority) error {
	if !s.answers || s.retired <= s.dropped {
		return nil
	}
	floor, waits := s.answered(a, s.retired)
	if own := c.answeredBelow(s.hash, floor); own < floor {
		floor, waits = own, c.self.Node
	}
	for _, node := range a.Admitted {
		var err error
		if node == waits && s.retired-floor > cmp.Or(c.roles.runs.starts.lateSlots, answersLate) {
			err = fmt.Errorf("WAITING(answers): A keeps the answers of each change since slot %d for this node. If it is away, that ends once it is back. If it is there, one of its calls never ended: a new session with A (a short cut of its network) or a takeover ends that, and a restart of its daemon does not", floor)
		}
		c.o.Report("answers of changes", node, err)
	}
	if floor <= s.dropped {
		return nil
	}
	cl, err := c.repl.roles.closureFor(s.hash)
	if err != nil {
		return err
	}
	if err := cl.serial.Sequence(ctx, func(context.Context) error {
		cl.view.Answers(cl.published.dropBelow(floor))
		return nil
	}); err != nil {
		return err
	}
	s.dropped = floor
	return nil
}

// pair is the last start that B keeps too, and all the last one that every node keeps, zero for none. all is due only once each
// node said that it noted the agreed one of before: so of two agreed starts behind each other, every node knows
// the first before anybody notes the second (keepstore.Starts.DropOld).
func (s *startRound) pair(a record.NormalAuthority, x startState) (pair, all keepstore.KeptStart) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pair = x.upTo(s.voiceOf(s.partner, x).at)
	lowest, noted := pair.Serial, true
	for _, node := range a.Admitted {
		if node == a.Sequencer.Node {
			continue
		}
		v := s.voiceOf(node, x)
		lowest, noted = min(lowest, v.at), noted && v.noted == x.agreed.Digest
	}
	if all = x.upTo(lowest); !noted || all.Digest == x.agreed.Digest {
		all = keepstore.KeptStart{}
	}
	return pair, all
}

// differing are the nodes that found another start than A, with what each said.
func (s *startRound) differing() map[record.UUID]error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[record.UUID]error{}
	for node, v := range s.voices {
		if v.differs() {
			out[node] = madeStart{Authority: v.asked.Authority, Serial: v.asked.Serial, Digest: v.asked.Digest}.differs(*v.said)
		}
	}
	return out
}

// stepStarts is A's part of driveStarts.
func (c *CatchUp) stepStarts(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash) {
	cfg, s := c.roles.runs.starts, r.starts
	x, err := c.startState(hash)
	if err != nil {
		s.stuck.Store(true)
		c.o.Report("start of a recovery", record.UUID{}, err)
		return
	}
	s.stopAt.Store(x.agreedIn(hash) + cmp.Or(cfg.stopSlots, slotsStop))
	pair, all := s.pair(a, x)
	if err := c.partnerLet(ctx, s, pair); err != nil {
		c.o.Report("start of a recovery", record.UUID{}, err)
	}
	if s.asks == nil || s.asks.over() {
		s.asks = beside(ctx, func(ctx context.Context) {
			for _, node := range a.Admitted {
				if node != a.Sequencer.Node && node != s.partner {
					c.askForStart(ctx, s, node, x)
				}
			}
		})
	}
	if s.run != nil && !s.run.over() {
		return
	}
	if err := c.dropAnswers(ctx, s, a); err != nil {
		c.o.Report("start of a recovery", record.UUID{}, err)
	}
	differing := s.differing()
	for node, err := range differing {
		s.stuck.Store(true)
		c.o.Report("start of a recovery", node, err)
	}
	if s.broken != nil {
		c.o.Report("start of a recovery", record.UUID{}, s.broken)
		return
	}
	last, now := x.last(), time.Now()
	switch {
	case s.retireDue(pair, hash, now):
		c.runStart(ctx, r, func(ctx context.Context) error { return c.retireBelow(ctx, r, pair) })
	case all.Digest != (record.Hash{}):
		c.runStart(ctx, r, func(ctx context.Context) error {
			if err := cfg.store.Agree(ctx, all.Digest); err != nil {
				return err
			}
			return cfg.dropOld(ctx, hash)
		})
	case len(differing) > 0: // no more for as long as this authority lasts
	case pair.Digest != last.Digest:
		c.runStart(ctx, r, func(ctx context.Context) error {
			_, room := cfg.patience()
			s.stuck.Store(c.askForStart(ctx, s, s.partner, x) >= room)
			return nil
		})
	default:
		if s.saysNothing(x, now) {
			c.runStart(ctx, r, func(ctx context.Context) error { c.askForStart(ctx, s, s.partner, x); return nil })
			return
		}
		if !c.nextStart(ctx, r, a, hash, x) && s.awaits(x, now) {
			c.runStart(ctx, r, func(ctx context.Context) error { c.askForStart(ctx, s, s.partner, x); return nil })
		}
	}
}

// awaits: B has every start and let go what it may, and its origin still awaited an answer when it said so. Unlike
// saysNothing it holds no next start up.
func (s *startRound) awaits(x startState, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, last := s.voiceOf(s.partner, x), x.last()
	return s.answers && last.Serial > 0 && now.Sub(v.told) >= startRetry && s.belowOf(s.partner, v) < last.Serial
}

// saysNothing: B has every start, and has yet to say that it noted the agreed one or let go what it may.
func (s *startRound) saysNothing(x startState, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, last := s.voiceOf(s.partner, x), x.last()
	return last.Serial > 0 && now.Sub(v.told) >= startRetry && (v.noted != x.agreed.Digest || s.let < last.Serial)
}

// nextStart makes the start behind the last one, if one is due and there is room for it. It says whether it began.
func (c *CatchUp) nextStart(ctx context.Context, r *catchUpRound, a record.NormalAuthority, hash record.Hash, x startState) bool {
	s, last := r.starts, x.last()
	now, crowded := time.Now(), c.crowded(last, hash) || s.startWanted(last.Serial)
	pause := cmp.Or(c.roles.runs.starts.pause, startPause)
	if now.Before(s.next) && (!crowded || now.Sub(s.made) < startRetry) || !crowded && !c.startDue(r, last, hash) {
		return false
	}
	if err := c.tooFarAhead(r, a, hash, x); err != nil {
		s.stuck.Store(true)
		c.o.Report("start of a recovery", record.UUID{}, err)
		return false
	}
	s.made, s.next = now, now.Add(pause)
	c.runStart(ctx, r, func(ctx context.Context) error { return c.makeStart(ctx, r, a) })
	return true
}

// tooFarAhead: a node lacks so much that no further start is made before it has more.
func (c *CatchUp) tooFarAhead(r *catchUpRound, a record.NormalAuthority, hash record.Hash, x startState) error {
	cfg := c.roles.runs.starts
	if last := x.last(); last.Digest == (record.Hash{}) || last.Digest == x.agreed.Digest {
		return nil
	}
	slots := x.last().Serial
	slots -= min(slots, x.agreedIn(hash))
	limit := cmp.Or(cfg.ahead, min(startsAhead, cmp.Or(c.roles.runs.partnerPin, partnerPinDefault)/4*3))
	most := cmp.Or(cfg.aheadSlots, slotsAhead)
	disk := cmp.Or(cfg.disk, diskAhead)
	if n, all := r.behind(a, x.agreed); n >= limit || all >= disk || slots >= most || cfg.store.HalfFull(hash) {
		return fmt.Errorf("WAITING(start): not every node has the starts behind the last agreed one, of slot %d. There are %d slots behind it, of the %d that there may be, with %d bytes of A's journal, of %d, and %d bytes of all journals as a report counts them, of %d, or the store of starts is half full. No later start is made until the node that is away has them, or a takeover goes on without it", x.agreed.Serial, slots, most, n, limit, all, disk)
	}
	return nil
}

// behind are the bytes that A's own journal has from the cut of the start at on, and what all journals and copies of authority a here have
// from there on as a report counts it (record.WorkOf), by whole instances. A copy that is not open now counts nothing: without it no start is
// made anyway.
func (r *catchUpRound) behind(a record.NormalAuthority, at keepstore.KeptStart) (own, all int64) {
	from := func(s record.OriginStream) uint64 {
		if cut := at.At(s); cut != nil {
			return cut.Sequence
		}
		return 1
	}
	add := func(s record.OriginStream, src *segment.OriginSource) {
		if !under(a, s) {
			return
		}
		for _, in := range append(src.LowerInstances(), src.Instances()...) {
			if in.Last >= from(s) {
				all += in.Bytes + int64(in.Last-in.First+1)*record.ReportFrameRoom //nolint:gosec // an instance has 4096 frames at the most
			}
		}
	}
	add(r.own.Stream(), r.own.OriginSource)
	for _, j := range r.earlier {
		add(j.Stream(), j.OriginSource)
	}
	if r.receiver != nil {
		for _, s := range r.receiver.Copies() {
			if ev, err := r.receiver.CopyEvidence(s); err == nil {
				add(s, ev.Source)
			}
		}
	}
	return pinnedBytes(r.own.OriginSource, from(r.own.Stream())), all
}

// askForStart asks node for the next start that it lacks. A question is not acknowledged, so each step asks again. owes is
// for how long it has not answered.
func (c *CatchUp) askForStart(ctx context.Context, s *startRound, node record.UUID, x startState) (owes time.Duration) {
	ask, owes := s.question(node, x, time.Now())
	if ask == nil {
		if len(x.kept) > 0 && len(s.differing()) == 0 {
			c.o.Report("start of a recovery", node, nil)
		}
		return 0
	}
	err := fmt.Errorf("%w: no session", ErrNotReady)
	if l, ok := c.repl.auth.Expected(node); ok {
		err = c.transport.carrier.controlTo(ctx, l, *ask)
	}
	if says, _ := c.roles.runs.starts.patience(); owes > says {
		c.o.Report("start of a recovery", node, errors.Join(fmt.Errorf("WAITING(start): the node has not made the start at slot %d yet, so nothing behind the last start that all nodes have leaves the disks", ask.Serial), err))
	}
	return owes
}

// partnerLet is A's: once B says that it let go what lies below the start pair, that room is free again (RunGate).
func (c *CatchUp) partnerLet(ctx context.Context, s *startRound, pair keepstore.KeptStart) error {
	s.mu.Lock()
	let := min(s.let, pair.Serial) // of more A knows nothing
	s.mu.Unlock()
	if let <= s.counted {
		return nil
	}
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
	return nil
}
