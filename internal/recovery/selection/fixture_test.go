package selection

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var (
	nodeA = launch(9)
	o1    = launch(1)
	o2    = launch(2)
	o3    = launch(3)
)

func launch(n byte) record.Launch {
	var l record.Launch
	l.Node[0], l.Incarnation[0], l.Incarnation[1] = n, n, 1
	return l
}

func stream(o record.Launch) record.OriginStream {
	s := record.OriginStream{Epoch: 1, Origin: o.Node, Journal: o.Node}
	s.Cluster[0], s.Volume[0] = 0xC, 0xF
	return s
}

func ref(o record.Launch, seq uint64, kind uint16) record.NormalRef {
	return refHash(o, seq, kind, "")
}

func refHash(o record.Launch, seq uint64, kind uint16, salt string) record.NormalRef {
	h := sha256.Sum256(fmt.Appendf(nil, "%x/%d/%d/%s", o.Node, seq, kind, salt))
	return record.NormalRef{Stream: stream(o), Sequence: seq, Creator: o, Kind: kind, SHA256: record.Hash(h)}
}

func grantRef(serial uint64) record.NormalRef { return ref(nodeA, serial, record.NormalGrantKind) }

func holder(o record.Launch, through uint64) record.SourceCoverage {
	return record.SourceCoverage{Stream: stream(o), Holder: o, Through: through, Last: ref(o, through, record.NormalChoiceKind)}
}

// replica is a durable prefix of o's stream held by another node.
func replica(o, at record.Launch, through uint64) record.SourceCoverage {
	s := holder(o, through)
	s.Holder = at
	return s
}

// scenario builds verified survey input slot by slot.
type scenario struct{ in Input }

func newScenario(origins ...record.Launch) *scenario {
	return &scenario{in: Input{Origins: origins, Frontier: Frontier{Basis: FrontierSealedLedger}}}
}

// grant issues the next serial to origin o.
func (s *scenario) grant(o record.Launch, deps ...record.NormalRef) uint64 {
	serial := uint64(len(s.in.Grants)) + 1
	s.in.Grants = append(s.in.Grants, Grant{Ref: grantRef(serial), Serial: serial, Predecessor: serial - 1, Origin: o, Dependencies: deps})
	s.in.Frontier.Through = serial
	return serial
}

// choose records o's durable choice for serial at position pos; its
// fragment sits at pos-1.
func (s *scenario) choose(serial uint64, o record.Launch, pos uint64, commit bool) record.NormalRef {
	c := Choice{Ref: ref(o, pos, record.NormalChoiceKind), Grant: grantRef(serial), Commit: commit,
		Fragments: []record.NormalRef{ref(o, pos-1, record.NormalFragmentKind)}}
	s.in.Choices = append(s.in.Choices, c)
	return c.Ref
}

func (s *scenario) closed(o record.Launch, state uint8, issued uint64) {
	r := record.OriginCloseReport{Origin: o, Reporter: o, State: state, IssuedThrough: issued}
	s.in.Reports = append(s.in.Reports, CloseReport{r})
}

// disks seals the disks of nodes, the whole set S: each has its own journal up to the last
// frame that the evidence has of it by now.
func (s *scenario) disks(nodes ...record.Launch) {
	s.in.Admitted, s.in.Disks = nil, nil
	for _, n := range nodes {
		e := End{Stream: stream(n), First: 1, Frames: map[uint64]record.NormalRef{}}
		add := func(refs ...record.NormalRef) {
			for _, r := range refs {
				if r.Stream == e.Stream {
					e.Through, e.Frames[r.Sequence] = max(e.Through, r.Sequence), r
				}
			}
		}
		for _, g := range s.in.Grants {
			add(g.Ref)
		}
		for _, c := range s.in.Choices {
			add(c.Ref)
			add(c.Fragments...)
		}
		s.in.Admitted = append(s.in.Admitted, n.Node)
		s.in.Disks = append(s.in.Disks, Disk{Node: n.Node, Ends: []End{e}})
	}
}

func (s *scenario) source(c ...record.SourceCoverage) { s.in.Sources = append(s.in.Sources, c...) }

// k1k3 is worked check 1: K1 O1 overwrite to O1:10, K2 outside O2 truncate
// to O2:12, K3 O1 extend to O1:20 depending on both.
func k1k3() *scenario {
	s := newScenario(o1, o2)
	k1 := s.grant(o1)
	s.choose(k1, o1, 10, true)
	k2 := s.grant(o2)
	s.choose(k2, o2, 12, true)
	k3 := s.grant(o1, ref(o1, 10, record.NormalChoiceKind), ref(o2, 12, record.NormalChoiceKind))
	s.choose(k3, o1, 20, true)
	s.closed(o1, 3, 3)
	s.closed(o2, 3, 3)
	s.source(holder(o1, 20), holder(o2, 12))
	return s
}

func wantReady(t *testing.T, d Decision) {
	t.Helper()
	if !d.Ready() {
		t.Fatalf("decision blocked: %+v", d.Blocks)
	}
}

func wantBlock(t *testing.T, d Decision, reason Reason, serial uint64) {
	t.Helper()
	if d.Ready() || len(d.Cut) != 0 {
		t.Fatalf("decision not blocked, want %s; cut %+v", reason, d.Cut)
	}
	for _, b := range d.Blocks {
		if b.Reason == reason && b.Serial == serial {
			return
		}
	}
	t.Fatalf("missing block %s at serial %d in %+v", reason, serial, d.Blocks)
}

func wantSlot(t *testing.T, d Decision, serial uint64, outcome Outcome, basis Basis) Slot {
	t.Helper()
	for _, s := range d.Cut {
		if s.Serial == serial {
			if s.Outcome != outcome || s.Basis != basis {
				t.Fatalf("slot %d = outcome %d basis %d, want %d/%d", serial, s.Outcome, s.Basis, outcome, basis)
			}
			return s
		}
	}
	t.Fatalf("slot %d missing from cut %+v", serial, d.Cut)
	return Slot{}
}
