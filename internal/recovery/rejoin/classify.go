package rejoin

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Class is the classification of one old local frame against the installed
// successor manifest (Takeover.md "Returning former A or B").
type Class uint8

const (
	RequiredSource  Class = iota + 1 // kept in place and pinned
	Covered                          // kept; a verified durable copy exists elsewhere
	DivergentSuffix                  // preserved read-only in the evidence tree
	Conflict                         // contradicts the manifest: quarantine
)

func (c Class) String() string {
	switch c {
	case RequiredSource:
		return "REQUIRED_SOURCE"
	case Covered:
		return "COVERED"
	case DivergentSuffix:
		return "DIVERGENT_SUFFIX"
	case Conflict:
		return "CONFLICT"
	}
	return "UNKNOWN"
}

// Manifest is what classification reads from the installed successor
// manifest and the retained obligations. All refs are exact.
type Manifest struct {
	// Cut is the selected cut of the predecessor history.
	Cut []selection.Slot
	// Referenced are frames the manifest names as durable sources (adopted
	// choices, fragments, results, acceptances, recovery graph nodes).
	Referenced []record.NormalRef
	// Sources are durable prefixes the manifest names; one whose holder is
	// the stream's origin node (any launch: the classified streams are the
	// returning node's own) keeps every frame it covers.
	Sources []record.SourceCoverage
	// Pins are frames a retained obligation still needs (offline replica,
	// checkpoint, transaction, result or snapshot pin).
	Pins []record.NormalRef
	// Held are frames a verified durable source elsewhere holds
	// byte-identically. Classify takes them as given: the caller lists only
	// copies of selected fragments (Takeover.md COVERED row).
	Held []record.NormalRef
	// Assertions are the retained durable-prefix assertions for the G-04 test.
	Assertions []segment.DurableAssertion
}

// Frame is one decoded old local frame.
type Frame struct {
	Ref     record.NormalRef
	Payload any
}

// Decode decodes the raw frames of segment.ReadOriginLocal.
func Decode(raws [][]byte) ([]Frame, error) {
	out := make([]Frame, 0, len(raws))
	for _, raw := range raws {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return nil, err
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, Frame{Ref: ref, Payload: r.Payload})
	}
	return out, nil
}

// Verdict is one frame's class and why.
type Verdict struct {
	Ref    record.NormalRef
	Class  Class
	Reason string
}

// TornVerdict is the class of a torn final frame.
type TornVerdict struct {
	Tail   record.TornTail
	Class  Class
	Reason string
}

// Plan is the classification of one old local stream. From is the first
// sequence of the divergent suffix (0: none, or quarantined).
type Plan struct {
	Stream record.OriginStream
	Frames []Verdict
	Torn   *TornVerdict
	From   uint64
}

// Quarantined reports whether any frame or the torn tail is a CONFLICT.
func (p Plan) Quarantined() bool {
	if p.Torn != nil && p.Torn.Class == Conflict {
		return true
	}
	return slices.ContainsFunc(p.Frames, func(v Verdict) bool { return v.Class == Conflict })
}

// Suffix returns the divergent suffix in the shape of
// segment.SuffixQuarantine: its first sequence, the exact refs of its
// complete frames and the torn tail, if any.
func (p Plan) Suffix() (from uint64, frames []record.NormalRef, torn *record.TornTail) {
	if p.From == 0 {
		return 0, nil, nil
	}
	for _, v := range p.Frames {
		if v.Ref.Sequence >= p.From {
			frames = append(frames, v.Ref)
		}
	}
	if p.Torn != nil {
		t := p.Torn.Tail
		torn = &t
	}
	return p.From, frames, torn
}

// Classify classifies every frame of one old local stream in order, then the
// torn tail. Precedence per frame: a contradiction is CONFLICT; a reference,
// pin or own-prefix source is REQUIRED_SOURCE; a verified copy elsewhere is
// COVERED; otherwise the frame's grant decides (see classifyBound). The
// divergent frames must form a suffix: one followed by a kept frame cannot
// leave without a hole and becomes CONFLICT.
func Classify(stream record.OriginStream, frames []Frame, torn *record.TornTail, m Manifest) Plan {
	c := newClassifier(stream, m)
	p := Plan{Stream: stream}
	divergent := false
	for _, f := range frames {
		v := c.frame(f, divergent)
		divergent = divergent || v.Class == DivergentSuffix
		p.Frames = append(p.Frames, v)
	}
	if torn != nil {
		p.Torn = classifyTorn(*torn, stream, m.Assertions)
	}
	enforceSuffix(&p)
	return p
}

func classifyTorn(t record.TornTail, stream record.OriginStream, asserted []segment.DurableAssertion) *TornVerdict {
	switch {
	case t.Stream != stream:
		return &TornVerdict{Tail: t, Class: Conflict, Reason: "torn tail of another stream"}
	case segment.ClassifyTornTail(t, asserted) == segment.TornQuarantine:
		return &TornVerdict{Tail: t, Class: Conflict, Reason: "bytes asserted durable are missing (G-04)"}
	}
	return &TornVerdict{Tail: t, Class: DivergentSuffix, Reason: "torn final frame never asserted durable (G-04)"}
}

// enforceSuffix turns every divergent frame before the last kept frame into
// a CONFLICT and sets From when the plan is not quarantined.
func enforceSuffix(p *Plan) {
	lastKept := -1
	for i, v := range p.Frames {
		if v.Class == RequiredSource || v.Class == Covered {
			lastKept = i
		}
	}
	for i := range lastKept {
		if p.Frames[i].Class == DivergentSuffix {
			p.Frames[i].Class, p.Frames[i].Reason = Conflict, "divergent frame before a kept frame"
		}
	}
	if p.Quarantined() {
		return
	}
	for _, v := range p.Frames {
		if v.Class == DivergentSuffix {
			p.From = v.Ref.Sequence
			return
		}
	}
	if p.Torn != nil {
		p.From = p.Torn.Tail.Sequence
	}
}

// classifier indexes the manifest once per stream.
type classifier struct {
	stream           record.OriginStream
	m                Manifest
	byGrant          map[record.NormalRef]selection.Slot
	bySerial         map[uint64]selection.Slot
	keep, held       map[record.NormalRef]bool
	ownSourceThrough uint64
}

func newClassifier(stream record.OriginStream, m Manifest) *classifier {
	c := &classifier{stream: stream, m: m, byGrant: map[record.NormalRef]selection.Slot{}, bySerial: map[uint64]selection.Slot{},
		keep: map[record.NormalRef]bool{}, held: map[record.NormalRef]bool{}}
	sources := slices.Clone(m.Sources)
	for _, s := range m.Cut {
		c.byGrant[s.Grant], c.bySerial[s.Serial] = s, s
		if s.Choice != nil {
			c.keep[*s.Choice] = true // the adopted durable choice
		}
		sources = append(sources, s.Sources...)
	}
	for _, r := range append(slices.Clone(m.Referenced), m.Pins...) {
		c.keep[r] = true
	}
	for _, r := range m.Held {
		c.held[r] = true
	}
	for _, s := range sources {
		if s.Stream == stream && s.Holder.Node == stream.Origin {
			c.ownSourceThrough = max(c.ownSourceThrough, s.Through)
		}
	}
	return c
}

func (c *classifier) frame(f Frame, afterDivergent bool) Verdict {
	v := Verdict{Ref: f.Ref}
	switch {
	case f.Ref.Stream != c.stream:
		v.Class, v.Reason = Conflict, "frame of another stream"
	case c.contradiction(f) != "":
		v.Class, v.Reason = Conflict, c.contradiction(f)
	case c.keep[f.Ref]:
		v.Class, v.Reason = RequiredSource, "referenced or pinned by the manifest"
	case f.Ref.Sequence <= c.ownSourceThrough:
		v.Class, v.Reason = RequiredSource, "inside a manifest source prefix held by this node"
	case c.held[f.Ref]:
		v.Class, v.Reason = Covered, "byte-identical copy verified durable elsewhere"
	default:
		v.Class, v.Reason = c.classifyBound(f, afterDivergent)
	}
	return v
}

// contradiction names a durable choice, grant or selection that the cut
// contradicts, or "".
func (c *classifier) contradiction(f Frame) string {
	switch p := f.Payload.(type) {
	case record.NormalGrant:
		if s, ok := c.bySerial[p.Slot.Serial]; ok && s.Grant != f.Ref {
			return "another grant was selected at this serial"
		}
	case record.OriginChoice:
		s, ok := c.byGrant[p.Grant]
		commit := p.Choice == 1
		switch {
		case commit && (!ok || s.Outcome != selection.OutcomeCommit):
			return "durable COMMIT the successor did not adopt"
		case commit && s.Choice != nil && *s.Choice != f.Ref:
			return "second COMMIT for an adopted slot"
		case !commit && ok && s.Outcome == selection.OutcomeCommit:
			return "durable DECLINE of a committed slot"
		}
	case record.SlotSelection:
		s, ok := c.byGrant[p.Grant]
		commit := p.Outcome == 1
		if ok && commit != (s.Outcome == selection.OutcomeCommit) || !ok && commit {
			return "selection against the selected outcome"
		}
	}
	return ""
}

// classifyBound decides a frame no reference, pin, source or copy keeps:
// evidence bound to a grant is required when the cut resolved that grant by
// an adopted durable choice, COMMIT or DECLINE (it is consistent evidence of
// adopted history), and divergent when the cut resolved it NO_EFFECT by
// sealed closed absence or never selected it. A grant frame is required
// when it is the selected grant, divergent past the cut. Unbound frames
// (open, frontier, barrier, ...) keep their place before the first divergent
// frame and join the suffix after it.
func (c *classifier) classifyBound(f Frame, afterDivergent bool) (Class, string) {
	grant, bound := grantOf(f)
	if !bound {
		if afterDivergent {
			return DivergentSuffix, "unbound frame after the divergent suffix began"
		}
		return RequiredSource, "unbound frame of the retained prefix"
	}
	if _, isGrant := f.Payload.(record.NormalGrant); isGrant {
		if _, ok := c.byGrant[f.Ref]; ok {
			return RequiredSource, "selected grant"
		}
		return DivergentSuffix, "grant past the selected cut"
	}
	s, ok := c.byGrant[grant]
	switch {
	case !ok:
		return DivergentSuffix, "evidence of a grant the successor never selected"
	case s.Outcome == selection.OutcomeCommit:
		return RequiredSource, "evidence of an adopted COMMIT"
	case s.Choice != nil:
		return RequiredSource, "evidence of an adopted DECLINE"
	}
	return DivergentSuffix, "evidence of a slot resolved NO_EFFECT by closed absence"
}

// grantOf returns the grant a frame is bound to.
func grantOf(f Frame) (record.NormalRef, bool) {
	switch p := f.Payload.(type) {
	case record.NormalGrant:
		return f.Ref, true
	case record.OriginChoice:
		return p.Grant, true
	case record.MemoryAcceptance:
		return p.Grant, true
	case record.SlotSelection:
		return p.Grant, true
	case record.NormalResult:
		return p.Grant, true
	case record.OriginFragment:
		ref, err := record.NormalReference(p.GrantBytes)
		return ref, err == nil
	}
	return record.NormalRef{}, false
}
