package recovery

import (
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// An origin that came back before has several launches in one stream. A completed return
// left nothing open: A admits a launch only after every slot of the ones before it is
// published. So a later seal is about the last launch alone, and the frames of the others
// are context: A has all of them, and the graph check covers them again.

var errReturns = errors.New("recovery: an earlier return is not complete")

// Returned are the reports in frames, a whole stream in order: one for each return.
func Returned(frames []Frame) (out [][]byte) {
	for _, f := range frames {
		if _, ok := f.Record.Payload.(record.LifetimeReport); ok {
			out = append(out, f.Raw)
		}
	}
	return out
}

// ReturnedInOrder reports whether each of the launches but the first, in order from 1,
// wrote the report of the one right before it, so none of them failed before that. Of a
// stream above a floor it says so from the launch on that wrote the first frame there.
func ReturnedInOrder(frames []Frame, order map[record.Launch]int) bool {
	seen := 1
	if len(frames) != 0 && frames[0].Ref.Sequence > 1 {
		if seen = order[frames[0].Ref.Creator]; seen == 0 {
			return false
		}
	}
	for _, raw := range Returned(frames) {
		f, err := record.DecodeNormal(raw)
		p, ok := f.Payload.(record.LifetimeReport)
		if err != nil || !ok || order[p.Old] != seen || order[f.Creator] != seen+1 {
			return false
		}
		seen++
	}
	return seen == len(order)
}

// launchesOf reads the launches of the origin from the reports of its returns.
func (b *serialBuilder) launchesOf(origin record.Launch, returns [][]byte) bool {
	b.launches = []record.Launch{origin}
	for i := len(returns) - 1; i >= 0; i-- {
		f, err := record.DecodeNormal(returns[i])
		ref, rerr := record.NormalReference(returns[i])
		p, ok := f.Payload.(record.LifetimeReport)
		if err != nil || rerr != nil || !ok || p.Successor != b.launches[0] || slices.Contains(b.launches, p.Old) || p.Authority != b.hash {
			return false
		}
		if _, held := b.before[ref]; !held {
			return false
		}
		b.launches = slices.Insert(b.launches, 0, p.Old)
		b.returns = slices.Insert(b.returns, 0, ref)
	}
	return true
}

// seal takes A's seal of the next completed return. The graph check compares it with its
// report, grants and acceptances.
func (b *serialBuilder) seal(p record.LifetimeSeal) bool {
	if b.now >= len(b.returns) || p.Old != b.launches[b.now] || p.Successor != b.launches[b.now+1] || p.Authority != b.hash ||
		p.IssuedThrough != b.l.IssuedThrough || !slices.Equal(p.Reports, b.returns[b.now:b.now+1]) {
		return false
	}
	b.now++
	c := b.current
	if c == nil || b.l.Grants[len(b.l.Grants)-1].Published == Yes {
		return len(p.Unresolved) == 0
	}
	a, ok := record.AdoptionOf(p, c.raw)
	c.adopted = a
	return ok
}

// lastLedger is the ledger of the last launch alone. Every slot of the others is published,
// and what A retained for them still says how far the origin's disk reached.
func (b *serialBuilder) lastLedger() (Ledger, error) {
	l := *b.l
	l.Grants, l.Retained, l.RetainedFrames = nil, nil, make(map[record.NormalRef][]byte)
	for _, g := range b.l.Grants {
		if b.claims[g.Ref].grant.OriginLaunch == l.Old {
			l.Grants = append(l.Grants, g)
			continue
		}
		if g.Published != Yes {
			return Ledger{}, errReturns
		}
		l.Earlier = append(l.Earlier, g.Ref)
	}
	for _, ref := range b.l.Retained {
		raw := b.l.RetainedFrames[ref]
		_, a, ok := retainedFrame(raw, ref, l.Authority)
		if !ok {
			return Ledger{}, errReturns
		}
		if b.claims[a.Grant].grant.OriginLaunch != l.Old {
			l.Assertions = append(l.Assertions, segment.AcceptanceAssertion(a))
			continue
		}
		l.Retained = append(l.Retained, ref)
		l.RetainedFrames[ref] = raw
	}
	return l, nil
}

// inOrder reports whether stream has one frame at each position, and each of the launch
// that was the origin's there: a launch begins with its report.
func (b *serialBuilder) inOrder(stream map[record.NormalRef][]byte, of record.OriginStream) bool {
	at, floor := make([]record.NormalRef, len(stream)), b.base.floor().At()
	for ref := range stream {
		if ref.Stream != of || ref.Sequence <= floor || ref.Sequence-floor > uint64(len(at)) || at[ref.Sequence-floor-1].Sequence != 0 {
			return false
		}
		at[ref.Sequence-floor-1] = ref
	}
	launch := 0
	for launch < len(b.returns) && b.returns[launch].Sequence <= floor {
		launch++
	}
	for _, ref := range at {
		if launch < len(b.returns) && ref == b.returns[launch] {
			launch++
		}
		if ref.Creator != b.launches[launch] {
			return false
		}
	}
	return launch == len(b.returns)
}
