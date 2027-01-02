package selection

import (
	"bytes"
	"cmp"
	"fmt"
	"sort"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// position is one immutable frame position; two refs at one position must
// name the same bytes.
type position struct {
	stream   record.OriginStream
	sequence uint64
}

// closure is what the survey proves about one old origin lifetime.
type closure struct {
	direct     bool // its own sealed report (or A's seal naming the successor's reports)
	report     Coverage
	equivalent bool // an accepted equivalent; it never proves absence
	noCopy     bool // that with FrontierNoCopy
}

type state struct {
	in       Input
	index    index
	blocks   map[Block]bool
	grants   map[uint64]Grant
	last     map[record.Launch]uint64 // by lastSerials
	choices  map[record.NormalRef]Choice
	closures map[record.Launch]closure
	sources  []record.SourceCoverage
	covers   map[record.OriginStream][]int // sources by their stream, in their order
	disks    map[record.UUID]Disk
	ends     map[record.OriginStream]End // the first one of each journal in disks
	absence  bool                        // every admitted disk was there to contradict a seal, or only that of the one lost node was not
	selected uint64                      // the highest slot that a disk names as selected
}

// Select resolves the verified survey into one ordered cut or block reasons.
// It is pure: the same Input always gives the same Decision.
func Select(in Input) Decision {
	s := &state{in: in, index: indexOf(in), blocks: map[Block]bool{}, grants: map[uint64]Grant{},
		choices: map[record.NormalRef]Choice{}, closures: map[record.Launch]closure{}, disks: map[record.UUID]Disk{}}
	for _, c := range in.Choices {
		s.choices[c.Ref] = c
	}
	frontier := s.checkFrontier()
	s.checkOrigins()
	s.checkDisks()
	s.checkLost()
	s.checkLostPartner()
	s.checkPositions()
	var cut []Slot
	if frontier {
		cut = s.resolveSlots()
	}
	if len(s.blocks) == 0 {
		return Decision{Cut: cut}
	}
	return Decision{Blocks: s.sortedBlocks()}
}

func (s *state) block(reason Reason, serial uint64, origin record.Launch, format string, args ...any) {
	s.blocks[Block{Reason: reason, Serial: serial, Origin: origin, Detail: fmt.Sprintf(format, args...)}] = true
}

func (s *state) sortedBlocks() []Block {
	out := make([]Block, 0, len(s.blocks))
	for b := range s.blocks {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Serial != b.Serial {
			return a.Serial < b.Serial
		}
		if a.Reason != b.Reason {
			return a.Reason < b.Reason
		}
		if a.Detail != b.Detail {
			return a.Detail < b.Detail
		}
		return cmp.Or(bytes.Compare(a.Origin.Node[:], b.Origin.Node[:]), bytes.Compare(a.Origin.Incarnation[:], b.Origin.Incarnation[:])) < 0
	})
	return out
}

// checkPositions quarantines two different refs for one frame position,
// across all evidence and every accepted durable prefix.
func (s *state) checkPositions() {
	seen := map[position]record.NormalRef{}
	add := func(refs ...record.NormalRef) {
		for _, r := range refs {
			key := position{r.Stream, r.Sequence}
			if old, ok := seen[key]; ok && old != r {
				s.block(ReasonContradiction, 0, r.Creator, "two frames at %x:%d", r.Stream.Origin, r.Sequence)
			}
			seen[key] = r
		}
	}
	for _, g := range s.in.Grants {
		add(g.Ref)
		add(g.Dependencies...)
	}
	for _, c := range s.in.Choices {
		add(c.Ref)
		add(c.Fragments...)
	}
	for _, sel := range s.in.Selections {
		add(sel.Ref, sel.Choice)
	}
	for _, r := range s.in.Results {
		add(r.Ref)
	}
	for _, c := range s.sources {
		add(c.Last)
		add(c.Dependencies...)
	}
}

// checkFrontier indexes the grants in (Base, Through] and verifies that the
// frontier has a positive basis and exactly one grant per serial, each
// following its predecessor. It reports whether slots can be resolved.
func (s *state) checkFrontier() bool {
	f := s.in.Frontier
	if f.Through < s.in.Base {
		s.block(ReasonContradiction, 0, record.Launch{}, "frontier %d below base %d", f.Through, s.in.Base)
		return false
	}
	ok := f.Basis != FrontierUnproven
	if !ok {
		s.block(ReasonUnknownFrontier, 0, record.Launch{}, "no positive frontier basis")
	}
	for _, g := range s.in.Grants {
		switch old, dup := s.grants[g.Serial]; {
		case g.Serial <= s.in.Base:
		case g.Serial > f.Through:
			s.block(ReasonContradiction, g.Serial, g.Origin, "grant beyond frontier %d", f.Through)
		case dup && old.Ref != g.Ref:
			s.block(ReasonContradiction, g.Serial, g.Origin, "two grants for one serial")
		default:
			s.grants[g.Serial] = g
		}
	}
	for k := s.in.Base + 1; k <= f.Through; k++ {
		g, found := s.grants[k]
		switch {
		case !found:
			s.block(ReasonUnknownFrontier, k, record.Launch{}, "no exact grant")
			ok = false
		case g.Predecessor != k-1:
			s.block(ReasonContradiction, k, g.Origin, "predecessor %d", g.Predecessor)
		}
	}
	return ok
}
