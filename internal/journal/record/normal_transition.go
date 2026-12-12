package record

import (
	"bytes"
	"encoding/binary"
)

// Normal 3.1 transition kinds of the RC02 addendum (docs/spec/Normal-format.md,
// "Transition kinds 17 and 18"). Kind 16 is reserved for RC01 and stays a
// hole: no payload decodes as 16 and no NormalRef may name it
// (knownNormalKind).
const (
	NormalForwardedReportKind    uint16 = 17
	NormalTransitionManifestKind uint16 = 18
)

// Manifest triggers (TransitionManifest.Trigger).
const (
	ManifestSequencer uint8 = iota + 1
	ManifestPartner
	ManifestCold
)

// MaxForwardedFrame is the largest original report frame a kind-17 frame can
// enclose: 8,388,608 minus the 398 bytes of fixed overhead.
const MaxForwardedFrame = 8388210

// ForwardedReport encloses the exact complete original report frame
// (OriginCloseReport or LifetimeSeal) so another node can hold it in its own
// stream. The enclosed creator is kept; the forwarder never becomes the
// report's creator. It carries no promise of its own.
type ForwardedReport struct {
	Transition UUID
	Original   NormalRef
	Frame      []byte `wire:"max=8388210"`
}

// TransitionManifest is the authenticated recovery manifest of one crash
// transition: it binds the successor authority, the promise, the closure
// reservation, both NormalRecovery copies, the reports and the exclusions.
// Encoding it proves byte-graph shape only, never activation.
type TransitionManifest struct {
	Transition          UUID
	Trigger             uint8  `wire:"enum=1:3"`
	Predecessors        []Hash `wire:"min=1,max=32,sort"`
	Successor           Hash
	Promise             TransitionPromise
	Reservation         Hash
	ReservationRevision uint64 `wire:"min=1"`
	Sequencer, Partner  Launch
	Recoveries          []NormalRef `wire:"min=2,max=2,sort"`
	Reports             []NormalRef `wire:"max=4096,sort"`
	Fences              []Hash      `wire:"max=4096,sort"`
	Frontend            UUID
}

func transitionKind(kind uint16) bool {
	return kind == NormalForwardedReportKind || kind == NormalTransitionManifestKind
}

// validateTransitionManifest checks the context-free manifest rules.
func validateTransitionManifest(v TransitionManifest) error {
	valid := v.Sequencer.Node != v.Partner.Node && v.Promise.Transition == v.Transition
	for _, p := range v.Predecessors {
		valid = valid && p != v.Successor
	}
	var seq, partner int
	for _, r := range v.Recoveries {
		valid = valid && r.Kind == NormalRecoveryKind
		switch {
		case r.Creator == v.Sequencer && r.Stream.Origin == v.Sequencer.Node:
			seq++
		case r.Creator == v.Partner && r.Stream.Origin == v.Partner.Node:
			partner++
		}
	}
	valid = valid && seq == 1 && partner == 1
	for _, r := range v.Reports {
		valid = valid && (r.Kind == NormalCloseKind || r.Kind == NormalLifetimeSealKind || r.Kind == NormalForwardedReportKind)
	}
	if !valid {
		return failure("normal transition manifest role/ref invariant")
	}
	return nil
}

// transitionContext binds a transition record to its creator header.
func transitionContext(r NormalRecord) error {
	switch p := r.Payload.(type) {
	case ForwardedReport:
		return forwardedContext(p)
	case TransitionManifest:
		if r.Creator != p.Sequencer && r.Creator != p.Partner {
			return failure("normal transition manifest creator is neither sequencer nor partner")
		}
	}
	return nil
}

// forwardedContext checks the enclosed frame: its envelope kind is inspected
// before recursive decoding, so a nested forwarded report (or any other kind)
// is refused without decoding it; then it must decode, validate and hash to
// exactly Original.
func forwardedContext(p ForwardedReport) error {
	if p.Original.Kind != NormalCloseKind && p.Original.Kind != NormalLifetimeSealKind {
		return failure("forwarded report original kind")
	}
	if len(p.Frame) < 24 || !bytes.Equal(p.Frame[:8], []byte("HFSNREC\x00")) || binary.BigEndian.Uint16(p.Frame[12:]) != p.Original.Kind {
		return failure("forwarded report enclosed kind")
	}
	ref, err := NormalReference(p.Frame)
	if err != nil {
		return err
	}
	if ref != p.Original {
		return failure("forwarded report enclosed bytes differ from original")
	}
	return nil
}

// ResolveForwarded returns a copy of frames in which every kind-17 frame also
// stands for its Original ref, so a graph naming the original report resolves
// it through the forwarded bytes. A forwarded frame that does not decode, or
// whose Original is already present with other bytes, is an error.
func ResolveForwarded(frames map[NormalRef][]byte) (map[NormalRef][]byte, error) {
	out := make(map[NormalRef][]byte, len(frames))
	for ref, b := range frames {
		out[ref] = b
	}
	for ref, b := range frames {
		if ref.Kind != NormalForwardedReportKind {
			continue
		}
		r, err := DecodeNormal(b)
		if err != nil {
			return nil, err
		}
		f, ok := r.Payload.(ForwardedReport)
		if !ok {
			return nil, failure("forwarded ref names another kind")
		}
		if have, ok := out[f.Original]; ok && !bytes.Equal(have, f.Frame) {
			return nil, failure("forwarded original differs from held bytes")
		}
		out[f.Original] = bytes.Clone(f.Frame)
	}
	return out, nil
}
