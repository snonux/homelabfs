package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	mixed "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/startproof"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
)

// Each node that may lead a recovery proves the starts inside the authority that runs, for itself and
// in the order in which A made them (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 14).
// What joins the nodes is in run_starts.go. Nothing is trimmed.

const (
	// maxStartSlots bounds the slots of one start. A capture verifies at most 4096 frames, and a
	// slot has up to 8 (item 5).
	maxStartSlots = 400
	// maxStartFrames leaves room for what B accepted of A's own work, which counts too and is in no
	// journal: two for each slot.
	maxStartFrames = 3000
)

// madeStart is what A says of a start that it made: enough for another node to make it too, and
// the digest that it then has to find.
type madeStart struct {
	Authority record.Hash
	Serial    uint64
	Base      record.Hash // the start that it was proven from, zero for the first baseline
	Digest    record.Hash
}

// takeoverLoader has what each takeover began from (keepstore.Takeovers).
type takeoverLoader interface {
	Load(ctx context.Context, successor record.Hash) (origintxn.Takeover, bool, error)
}

type startProver struct {
	takeovers takeoverLoader
	starts    *keepstore.Starts
	// first is the history without any start: its images and limits, and as Evidence only the first
	// baseline and which writes may be read.
	first fsservice.TransactionRecovery
	// frames are those of the streams of a, each durable on this node's disk, with a journal for each
	// admitted node, if only an empty one. An end that is not durable yet must not be among them. Those
	// below the frame at the cut of start may be left out; start is nil for none. Of each stream a reader may
	// stop behind what it has of the slots up to through; 0: it does not.
	frames func(ctx context.Context, a record.NormalAuthority, start *origintxn.Start, through uint64) (streamFrames, error)
	// slots and frameLimit are maxStartSlots and maxStartFrames if they are zero. Only tests set them.
	slots, frameLimit uint64
}

// streamFrames are the frames of an authority that a node has. For each stream of which a reader stopped at its
// bound, ends has the last frame that it handed in. If there is one, the frames are whole only up to the slot upTo.
type streamFrames struct {
	journals []origintxn.Journal
	ends     map[record.OriginStream]uint64
	upTo     uint64
}

// lacking is why no start lies at slot or behind it.
type lacking struct {
	slot uint64
	error
}

func (l lacking) Unwrap() error { return l.error }

// make is A's part: it makes and keeps the next start of a, the authority that runs, at the newest slot
// that gives one, and at most maxStartSlots behind the start base, zero for the first baseline. startproof.ErrNoPlace:
// there is none. Of the starts of a itself base has to be the last one that is kept, and the store
// refuses any other. The first start of a may go on from an earlier one than the last, and it has to
// where another node lacks that.
//
// short is a lacking: it names the lowest slot above the start, or above the last one if err is ErrNoPlace, that is not
// whole on this disk (fsapi.Unavailable). At a slot that A is still in that is as it should be. If it
// stays the same while the slots go on, a frame is missing here for good, and no start behind it will
// ever be made. It is also there if none of the slots that are read at once gives a start, and
// there are later ones: that does not change by itself either.
func (p *startProver) make(ctx context.Context, a record.NormalAuthority, base record.Hash) (out madeStart, short, err error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return out, nil, err
	}
	out.Base = base
	in, own, err := p.evidence(ctx, a, hash, base, 0)
	if err != nil {
		return out, nil, err
	}
	below := uint64(0)
	if s := in.Evidence.Start; s != nil && s.Checkpoint.Manifest.Authority == hash {
		below = s.Checkpoint.Manifest.Cut.Slot.Serial
	}
	newest := newestSlot(in.Evidence.Journals, hash)
	top := min(newest, below+cmp.Or(p.slots, maxStartSlots))
	if len(own.ends) > 0 {
		top = min(top, own.upTo)
	}
	for top > below+1 && own.tooFar(in.Evidence, top, cmp.Or(p.frameLimit, maxStartFrames)) {
		top = below + (top-below)/2
	}
	more := top < newest // there are slots that this call does not look at
	for stream := range own.ends {
		more = more || stream.Origin == a.Sequencer.Node
	}
	defer func() {
		if errors.Is(err, startproof.ErrNoPlace) && short == nil && more {
			short = lacking{below + 1, fmt.Errorf("no place for a start from slot %d to %d, and more is not read at once", below+1, max(top, below+1))}
		}
	}()
	err = fmt.Errorf("%w: no slot behind the last start", startproof.ErrNoPlace)
	for k := top; k > below; k-- {
		var s *origintxn.Start
		var made = in
		s, made.Images, err = startproof.Make(ctx, in, k)
		switch {
		case err == nil:
			if err = p.starts.Keep(ctx, *s, made.Images); err != nil {
				return out, short, err
			}
			out.Authority, out.Serial, out.Digest = hash, k, s.Digest
			return out, short, nil
		case ctx.Err() != nil:
			return out, short, ctx.Err()
		case errors.Is(err, mixed.ErrNoCut):
			return out, short, err // a volume has no slot up to here, so it has none at a lower one
		case errors.Is(err, startproof.ErrNoPlace):
		case errors.Is(err, fsapi.Unavailable):
			short = lacking{k, fmt.Errorf("slot %d: %w", k, err)}
			err = fmt.Errorf("%w: %w", startproof.ErrNoPlace, err)
		default:
			return out, short, err
		}
	}
	return out, short, err
}

// prove makes the start that A says it made, from this node's own evidence, and keeps it. The digest
// is this node's own, also if it is another one than A's: then fsapi.Stale comes with it, and the
// start is not kept. The starts have to be proven in A's order.
func (p *startProver) prove(ctx context.Context, a record.NormalAuthority, want madeStart) (record.Hash, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return record.Hash{}, err
	}
	if want.Authority != hash {
		return record.Hash{}, fmt.Errorf("normalnode: a start of another authority: %w", fsapi.Invalid)
	}
	if kept, ok := p.starts.Digest(hash, want.Serial); ok {
		if _, _, _, err := p.starts.LoadDigest(ctx, kept); err != nil { // its word counts only for a whole one
			return record.Hash{}, err
		}
		return kept, want.differs(kept)
	}
	in, _, err := p.evidence(ctx, a, hash, want.Base, want.Serial)
	if err != nil {
		return record.Hash{}, err
	}
	s, images, err := startproof.Make(ctx, in, want.Serial)
	if err != nil {
		return record.Hash{}, err
	}
	if err := want.differs(s.Digest); err != nil {
		return s.Digest, err
	}
	return s.Digest, p.starts.Keep(ctx, *s, images)
}

func (m madeStart) differs(own record.Hash) error {
	if own == m.Digest {
		return nil
	}
	return fmt.Errorf("normalnode: the start at slot %d of authority %x is %x here and %x at A, so nothing may be trimmed: %w", m.Serial, m.Authority[:4], own[:4], m.Digest[:4], fsapi.Stale)
}

// evidence is what a prefix of a is read from: the start base, or the first baseline if it is zero,
// what a began from, and its own frames here, through as in frames.
func (p *startProver) evidence(ctx context.Context, a record.NormalAuthority, hash, base record.Hash, through uint64) (in fsservice.TransactionRecovery, own streamFrames, err error) {
	in = p.first
	var start *origintxn.Start
	if base != (record.Hash{}) {
		s, images, ok, err := p.starts.LoadDigest(ctx, base)
		if err != nil {
			return in, own, err
		}
		if !ok {
			return in, own, fmt.Errorf("WAITING(start): start %x, which the next one is proven from, is not kept here: %w", base[:4], fsapi.Unavailable)
		}
		start, in.Images = s, images
	}
	if own, err = p.frames(ctx, a, start, through); err != nil {
		return in, own, err
	}
	t, ok, err := p.takeovers.Load(ctx, hash)
	if err != nil {
		return in, own, differs(err)
	}
	if !ok { // of the first authority there is none
		if err := beganAt(own.journals, hash, in.Evidence.Baseline); err != nil {
			return in, own, err
		}
		in.Evidence.Successor, in.Evidence.Journals, in.Evidence.Start = a, own.journals, start
		return in, own, nil
	}
	var began *origintxn.Start // only named: base is proven here, and is as good or better
	if t.Start != (record.Hash{}) {
		if start == nil {
			return in, own, fmt.Errorf("WAITING(start): authority %x began at start %x, and the next one is to be proven from the first baseline: %w", hash[:4], t.Start[:4], fsapi.Unavailable)
		}
		began = &origintxn.Start{Digest: t.Start}
	}
	e, err := t.Running(own.journals, began)
	if err != nil {
		return in, own, err
	}
	e.Start, e.OwnWrites, e.OthersWrites = start, in.Evidence.OwnWrites, in.Evidence.OthersWrites
	in.Evidence = e
	return in, own, nil
}

// tooFar: a start at slot k has to verify more than limit frames, or one that the reader stopped before. An
// error is left to Make.
func (f streamFrames) tooFar(e origintxn.RecoverInput, k, limit uint64) bool {
	p, _ := origintxn.PrefixAt(e.Successor, e.Start, e.Journals, k)
	frames := uint64(0)
	for _, s := range p.Sources {
		frames += s.Through - s.Anchor + 1
		if end, stopped := f.ends[s.Stream]; stopped && s.Through > end {
			return true
		}
	}
	return frames > limit
}

// beganAt refuses an authority whose grants name another history than the first baseline: then it is
// not the first one, and what it began from is not here yet.
func beganAt(own []origintxn.Journal, hash, baseline record.Hash) error {
	for _, j := range own {
		for _, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				return err
			}
			began, of := baseline, hash
			if g, ok := r.Payload.(record.NormalGrant); ok {
				began, of = g.Baseline, g.Slot.Authority
			} else if h, ok := record.PhaseGrant(r.Payload); ok {
				began, of = h.Baseline, h.Slot.Authority
			}
			if of == hash && began != baseline {
				return fmt.Errorf("WAITING(takeover): what authority %x began from is not kept here, and it is not the first one: %w", hash[:4], fsapi.Unavailable)
			}
		}
	}
	return nil
}

// newestSlot is the highest slot of the authority that A has selected.
func newestSlot(journals []origintxn.Journal, hash record.Hash) (serial uint64) {
	for _, j := range journals {
		for _, raw := range j.Frames {
			if r, err := record.DecodeNormal(raw); err == nil {
				if s, ok := r.Payload.(record.SlotSelection); ok && s.Slot.Authority == hash {
					serial = max(serial, s.Slot.Serial)
				}
			}
		}
	}
	return serial
}
