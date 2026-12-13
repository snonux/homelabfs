package rejoin

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

var (
	oldA  = launch(1, 1)
	newA  = launch(1, 2)
	nodeB = launch(2, 1)
	nodeC = launch(3, 1)
	other = launch(4, 1)
)

func launch(node, inc byte) record.Launch {
	var l record.Launch
	l.Node[0], l.Incarnation[0], l.Incarnation[1] = node, inc, 1
	return l
}

func streamOf(l record.Launch) record.OriginStream {
	s := record.OriginStream{Epoch: 1, Origin: l.Node, Journal: l.Node}
	s.Cluster[0], s.Volume[0] = 0xC, 0xF
	return s
}

func refAt(l record.Launch, seq uint64, kind uint16, salt string) record.NormalRef {
	h := sha256.Sum256(fmt.Appendf(nil, "%x/%d/%d/%s", l.Node, seq, kind, salt))
	return record.NormalRef{Stream: streamOf(l), Sequence: seq, Creator: l, Kind: kind, SHA256: record.Hash(h)}
}

// ledger builds A's old local stream frame by frame.
type ledger struct{ frames []Frame }

func (l *ledger) add(kind uint16, payload any) record.NormalRef {
	ref := refAt(oldA, uint64(len(l.frames))+1, kind, "")
	l.frames = append(l.frames, Frame{Ref: ref, Payload: payload})
	return ref
}

func (l *ledger) grant(serial uint64) record.NormalRef {
	return l.add(record.NormalGrantKind, record.NormalGrant{Slot: record.OrderedSlot{Serial: serial}})
}

func (l *ledger) accept(g record.NormalRef, phase uint8) record.NormalRef {
	return l.add(record.NormalAcceptanceKind, record.MemoryAcceptance{Grant: g, Phase: phase})
}

func (l *ledger) choice(g record.NormalRef, serial uint64, commit bool) record.NormalRef {
	c := uint8(2)
	if commit {
		c = 1
	}
	return l.add(record.NormalChoiceKind, record.OriginChoice{Grant: g, Slot: record.OrderedSlot{Serial: serial}, Choice: c})
}

func slot(serial uint64, g record.NormalRef, commit bool, choice *record.NormalRef) selection.Slot {
	s := selection.Slot{Serial: serial, Grant: g, Outcome: selection.OutcomeNoEffect, Choice: choice}
	if commit {
		s.Outcome = selection.OutcomeCommit
	}
	return s
}

func classes(p Plan) string {
	var b strings.Builder
	for _, v := range p.Frames {
		b.WriteString(v.Class.String()[:1])
	}
	if p.Torn != nil {
		b.WriteString("/" + p.Torn.Class.String()[:1])
	}
	return b.String()
}

// TestClassifyDivergentSuffixOfStagedSlot is R07's core: A's grant of the
// last slot is a required source (the cut names it), its acceptances of a
// slot the successor resolved NO_EFFECT are the divergent suffix.
func TestClassifyDivergentSuffixOfStagedSlot(t *testing.T) {
	var l ledger
	g1 := l.grant(1)
	l.accept(g1, 1)
	l.accept(g1, 2)
	g2 := l.grant(2)
	l.accept(g2, 1)
	m := Manifest{Cut: []selection.Slot{slot(1, g1, true, nil), slot(2, g2, false, nil)}}
	p := Classify(streamOf(oldA), l.frames, nil, m)
	if got := classes(p); got != "RRRRD" || p.Quarantined() || p.From != 5 {
		t.Fatalf("classes %s from %d quarantined %v", got, p.From, p.Quarantined())
	}
	from, frames, torn := p.Suffix()
	if from != 5 || len(frames) != 1 || frames[0] != l.frames[4].Ref || torn != nil {
		t.Fatalf("suffix %d %v %v", from, frames, torn)
	}
}

func TestClassifyCoveredReferencedPinnedAndSourced(t *testing.T) {
	var l ledger
	g1 := l.grant(1)
	a1 := l.accept(g1, 1)
	a2 := l.accept(g1, 2)
	l.accept(g1, 3)
	g2 := l.grant(2)
	a4 := l.accept(g2, 1)
	a5 := l.accept(g2, 1)
	m := Manifest{
		Cut:        []selection.Slot{slot(1, g1, true, nil), slot(2, g2, false, nil)},
		Held:       []record.NormalRef{a1},
		Referenced: []record.NormalRef{a2},
		Pins:       []record.NormalRef{a4},
	}
	p := Classify(streamOf(oldA), l.frames, nil, m)
	if got := classes(p); got != "RCRRRRD" || p.From != 7 {
		t.Fatalf("classes %s from %d", got, p.From)
	}
	// The manifest naming A's own old prefix as a source keeps all of it.
	m.Sources = []record.SourceCoverage{{Stream: streamOf(oldA), Holder: oldA, Through: a5.Sequence, Last: a5}}
	if got := classes(Classify(streamOf(oldA), l.frames, nil, m)); got != "RRRRRRR" {
		t.Fatalf("own source: classes %s", got)
	}
	// A source held by another node does not make A's copy required.
	m.Sources[0].Holder = nodeB
	if got := classes(Classify(streamOf(oldA), l.frames, nil, m)); got != "RCRRRRD" {
		t.Fatalf("other holder: classes %s", got)
	}
}

func TestClassifyChoicesAgainstTheCut(t *testing.T) {
	for name, tc := range map[string]struct {
		commit, outcome bool
		adopted         bool
		want            string
	}{
		"adopted-commit":        {commit: true, outcome: true, adopted: true, want: "RR"},
		"commit-vs-no-effect":   {commit: true, outcome: false, want: "RC"},
		"second-commit":         {commit: true, outcome: true, want: "RC"},
		"decline-vs-commit":     {commit: false, outcome: true, want: "RC"},
		"adopted-decline":       {commit: false, outcome: false, adopted: true, want: "RR"},
		"decline-closed-absent": {commit: false, outcome: false, want: "RD"},
	} {
		t.Run(name, func(t *testing.T) {
			var l ledger
			g := l.grant(1)
			c := refAt(oldA, 2, record.NormalChoiceKind, "")
			var choice *record.NormalRef
			if tc.adopted {
				choice = &c
			} else if tc.outcome {
				other := refAt(other, 9, record.NormalChoiceKind, "")
				choice = &other
			}
			l.choice(g, 1, tc.commit)
			p := Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g, tc.outcome, choice)}})
			if got := classes(p); got != tc.want || p.Quarantined() != strings.Contains(tc.want, "C") {
				t.Fatalf("classes %s quarantined %v", got, p.Quarantined())
			}
		})
	}
}

func TestClassifyGrantsAndCommitsPastTheCut(t *testing.T) {
	var l ledger
	g1 := l.grant(1)
	g2 := l.grant(2)
	l.accept(g2, 1)
	p := Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g1, true, nil)}})
	if got := classes(p); got != "RDD" || p.From != 2 {
		t.Fatalf("grant past the cut: classes %s from %d", got, p.From)
	}
	// A different grant at a selected serial contradicts the cut.
	l = ledger{}
	l.grant(1)
	p = Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, refAt(oldA, 1, record.NormalGrantKind, "other"), true, nil)}})
	if got := classes(p); got != "C" || !p.Quarantined() {
		t.Fatalf("contradicting grant: classes %s", got)
	}
	// A durable COMMIT whose grant the successor never selected.
	l = ledger{}
	g1 = l.grant(1)
	g2 = l.grant(2)
	l.choice(g2, 2, true)
	if got := classes(Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g1, true, nil)}})); got != "RDC" {
		t.Fatalf("unadopted commit: classes %s", got)
	}
}

// TestClassifyAdoptedDeclineKeepsItsEvidence: the PREPARED and CHOICE
// acceptances and the NO_EFFECT result of a slot whose DECLINE the successor
// adopted are consistent evidence, not a divergent suffix.
func TestClassifyAdoptedDeclineKeepsItsEvidence(t *testing.T) {
	var l ledger
	g := l.grant(1)
	l.accept(g, 1)
	l.accept(g, 2)
	l.add(record.NormalResultKind, record.NormalResult{Grant: g})
	decline := refAt(nodeC, 4, record.NormalChoiceKind, "")
	if got := classes(Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g, false, &decline)}})); got != "RRRR" {
		t.Fatalf("adopted decline: classes %s", got)
	}
	if got := classes(Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g, false, nil)}})); got != "RDDD" {
		t.Fatalf("closed absence: classes %s", got)
	}
}

// TestClassifyDivergentMustBeASuffix: a kept frame after a divergent one
// would leave a hole; the divergent frame becomes a CONFLICT.
func TestClassifyDivergentMustBeASuffix(t *testing.T) {
	var l ledger
	g1 := l.grant(1)
	l.accept(g1, 1)
	g2 := l.grant(2)
	m := Manifest{Cut: []selection.Slot{slot(1, g1, false, nil), slot(2, g2, true, nil)}}
	p := Classify(streamOf(oldA), l.frames, nil, m)
	if got := classes(p); got != "RCR" || !p.Quarantined() || p.From != 0 {
		t.Fatalf("classes %s from %d", got, p.From)
	}
	// Unbound frames after the first divergent frame join the suffix.
	l = ledger{}
	g1 = l.grant(1)
	l.accept(g1, 1)
	l.add(record.NormalFrontierKind, record.NormalFrontier{})
	if got := classes(Classify(streamOf(oldA), l.frames, nil, Manifest{Cut: []selection.Slot{slot(1, g1, false, nil)}})); got != "RDD" {
		t.Fatalf("unbound after divergent: classes %s", got)
	}
}

// TestClassifyTornTailG04: a torn final frame is divergent only when no
// retained durable-prefix assertion reaches it.
func TestClassifyTornTailG04(t *testing.T) {
	var l ledger
	g1 := l.grant(1)
	torn := record.TornTail{Stream: streamOf(oldA), Sequence: 2, Length: 7}
	m := Manifest{Cut: []selection.Slot{slot(1, g1, true, nil)}}
	p := Classify(streamOf(oldA), l.frames, &torn, m)
	if got := classes(p); got != "R/D" || p.From != 2 {
		t.Fatalf("releasable: classes %s from %d", got, p.From)
	}
	if from, frames, tt := p.Suffix(); from != 2 || len(frames) != 0 || tt == nil || *tt != torn {
		t.Fatalf("suffix %d %v %v", from, frames, tt)
	}
	m.Assertions = []segment.DurableAssertion{{Stream: streamOf(oldA), Through: 2}}
	if p = Classify(streamOf(oldA), l.frames, &torn, m); classes(p) != "R/C" || !p.Quarantined() {
		t.Fatalf("asserted durable: classes %s", classes(p))
	}
	// An assertion on another stream does not count.
	m.Assertions = []segment.DurableAssertion{{Stream: streamOf(nodeC), Through: 9}}
	if p = Classify(streamOf(oldA), l.frames, &torn, m); classes(p) != "R/D" {
		t.Fatalf("other stream: classes %s", classes(p))
	}
}

func TestClassifyForeignFrameIsConflict(t *testing.T) {
	f := Frame{Ref: refAt(nodeC, 1, record.NormalFrontierKind, ""), Payload: record.NormalFrontier{}}
	if p := Classify(streamOf(oldA), []Frame{f}, nil, Manifest{}); classes(p) != "C" {
		t.Fatalf("classes %s", classes(p))
	}
}
