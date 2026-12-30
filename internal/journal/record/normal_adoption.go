package record

import "bytes"

// Adoption lets the successor launch of a restarted origin end the one slot that its
// earlier launch left open. It is what a LifetimeSeal of A says about that slot, for the
// checks that otherwise ask for a frame of the grant's own launch: if the seal has the
// grant as unresolved, only the successor's DECLINE chooses, else only the choice of the
// earlier launch does. The nil Adoption changes nothing.
type Adoption struct {
	slot           OrderedSlot
	origin         OriginStream
	old, successor Launch
	declines       bool
	unstaged       bool // the earlier launch's disk has no fragment: the successor writes it
}

// AdoptionOf reads it from a seal and the exact grant frame. false: the seal does not
// have that grant, or not under its authority and launch.
func AdoptionOf(s LifetimeSeal, grantFrame []byte) (*Adoption, bool) {
	ref, err := NormalReference(grantFrame)
	if err != nil {
		return nil, false
	}
	r, err := DecodeNormal(grantFrame)
	g, ok := r.Payload.(NormalGrant)
	if err != nil || !ok {
		return nil, false
	}
	return AdoptionOfGrant(s, ref, g)
}

// AdoptionOfGrant is AdoptionOf for a caller who has decoded the frame ref already. Of g
// only the slot, the origin and its launch count.
func AdoptionOfGrant(s LifetimeSeal, ref NormalRef, g NormalGrant) (*Adoption, bool) {
	if !containsRef(s.Grants, ref) || g.OriginLaunch != s.Old || g.Slot.Authority != s.Authority || s.Successor.Node != s.Old.Node || s.Successor == s.Old {
		return nil, false
	}
	return &Adoption{slot: g.Slot, origin: g.Origin, old: s.Old, successor: s.Successor, declines: containsRef(s.Unresolved, ref)}, true
}

// Unstaged is a for a slot of which the earlier launch's disk has nothing at all: only the
// successor's fragment counts then, and no longer one that the earlier launch had sent
// (Takeover part 2, stage-then-DECLINE). false: the seal does not end the slot that way.
func (a *Adoption) Unstaged() (*Adoption, bool) {
	if a == nil || !a.declines {
		return nil, false
	}
	b := *a
	b.unstaged = true
	return &b, true
}

// Stages reports whether creator may have written the fragment of the slot.
func (a *Adoption) Stages(slot OrderedSlot, origin, creator Launch) bool {
	if a.of(slot, origin) && a.unstaged {
		return creator == a.successor
	}
	return creator == origin
}

func (a *Adoption) of(slot OrderedSlot, origin Launch) bool {
	return a != nil && a.slot == slot && a.old == origin
}

// Chooses reports whether creator may have made the choice of the slot, whose grant names
// the launch origin.
func (a *Adoption) Chooses(slot OrderedSlot, origin, creator Launch, choice uint8) bool {
	if a.of(slot, origin) && a.declines {
		return creator == a.successor && choice == 2
	}
	return creator == origin
}

// Ends reports whether creator may have written the result of the slot.
func (a *Adoption) Ends(slot OrderedSlot, origin, creator Launch) bool {
	if a.of(slot, origin) && creator == a.successor {
		return true
	}
	return creator == origin && (!a.of(slot, origin) || !a.declines)
}

// Holds reports whether holder speaks for the durable frames of the slot's origin. The
// successor continues the same stream, so it speaks for those of the earlier launch too.
func (a *Adoption) Holds(slot OrderedSlot, origin, holder Launch) bool {
	return holder == origin || a.of(slot, origin) && holder == a.successor
}

// Successor is the launch that ends the slot.
func (a *Adoption) Successor() Launch { return a.successor }

// Declines reports whether the slot ends without effect.
func (a *Adoption) Declines() bool { return a.declines }

// OpenWrite is what the earlier launch wrote for the slot that was open at its end: its
// fragment, and perhaps its choice and its result.
type OpenWrite struct {
	Grant                    NormalGrant
	GrantRef                 NormalRef
	Fragment, Choice, Result []byte
}

// OpenWriteOf decodes the frames, in stream order. They must be of one creator and
// stream and belong to one grant. It does not say whether A still needs any of them.
func OpenWriteOf(frames [][]byte) (OpenWrite, bool) {
	var w OpenWrite
	if len(frames) == 0 || len(frames) > 3 {
		return w, false
	}
	var last NormalRef
	for i, raw := range frames {
		ref, err := NormalReference(raw)
		r, derr := DecodeNormal(raw)
		if err != nil || derr != nil || i > 0 && (ref.Stream != last.Stream || ref.Creator != last.Creator || ref.Sequence <= last.Sequence || r.Operation != w.Grant.Operation) {
			return w, false
		}
		ok := false
		switch p := r.Payload.(type) {
		case OriginFragment:
			g, err := DecodeNormal(p.GrantBytes)
			w.Grant, ok = g.Payload.(NormalGrant)
			w.GrantRef, _ = NormalReference(p.GrantBytes)
			w.Fragment, ok = raw, ok && err == nil && i == 0
		case OriginChoice:
			w.Choice, ok = raw, i == 1 && p.Grant == w.GrantRef && p.Slot == w.Grant.Slot && len(p.Fragment) == 1 && p.Fragment[0] == last
		case NormalResult:
			w.Result, ok = raw, i == 2 && p.Grant == w.GrantRef && p.Selected.Slot == w.Grant.Slot
		}
		if !ok {
			return w, false
		}
		last = ref
	}
	return w, true
}

// EndFrame is the result that creator writes for w at position, after it has checked A's
// certificate against choice, the durable choice of the slot. The value is the one that the
// grant fixed for that outcome.
func (w OpenWrite) EndFrame(certificate, choice []byte, position uint64, creator Launch, at Time) ([]byte, error) {
	cert, err := NormalReference(certificate)
	if err != nil {
		return nil, err
	}
	s, err := DecodeNormal(certificate)
	if err != nil {
		return nil, err
	}
	chosen, err := NormalReference(choice)
	if err != nil {
		return nil, err
	}
	c, err := DecodeNormal(choice)
	if err != nil {
		return nil, err
	}
	p, ok := s.Payload.(SlotSelection)
	q, chose := c.Payload.(OriginChoice)
	g := w.Grant
	same := (p.Predecessor == nil) == (g.Predecessor == nil) && (p.Predecessor == nil || *p.Predecessor == *g.Predecessor)
	if !ok || !chose || q.Grant != w.GrantRef || p.Grant != w.GrantRef || p.Slot != g.Slot || p.Choice != chosen || p.Outcome != q.Choice || !same ||
		s.Creator != g.Slot.Sequencer || s.Operation != g.Operation || chosen.Stream != g.Origin || creator.Node != g.OriginLaunch.Node ||
		position <= chosen.Sequence || len(p.Volumes) != 1 || !bytes.Equal(p.Volumes[0][:], g.Origin.Volume[:]) {
		return nil, failure("certificate does not end the open write")
	}
	value := g.Result
	if q.Choice == 2 {
		value = g.NoEffectResult
	}
	return EncodeNormal(NormalRecord{Stream: g.Origin, Sequence: position, Operation: g.Operation, Creator: creator, Observed: at,
		Payload: NormalResult{Grant: w.GrantRef, Selected: SelectedRef{Slot: g.Slot, Certificate: cert}, Value: value}})
}
