package selection_test

import (
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/selection/squaretest"
)

// random makes an Input of a few slots, and then breaks it in some places. All is taken from small sets, so that what belongs
// together meets, and also what does not.
type random struct {
	*rand.Rand
	in       selection.Input
	launches []record.Launch // two of each of three nodes; the first one is the sequencer
	at       map[record.Launch]uint64
}

func newRandom(seed uint64) *random {
	r := &random{Rand: rand.New(rand.NewPCG(seed, 11)), at: map[record.Launch]uint64{}}
	for n := range byte(3) {
		for i := range byte(2) {
			r.launches = append(r.launches, record.Launch{Node: record.UUID{n + 1}, Incarnation: record.UUID{n + 1, i + 1}})
		}
	}
	return r
}

func (r *random) one(in int) bool { return r.IntN(in) == 0 }

func (r *random) ref(l record.Launch, journal byte, seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: record.OriginStream{Epoch: 1, Origin: l.Node, Journal: record.UUID{journal}}, Sequence: seq, Creator: l, Kind: kind,
		SHA256: record.Hash{l.Node[0], journal, byte(seq), byte(seq >> 8)}}
}

// frame is the next one in the journal of the node of l.
func (r *random) frame(l record.Launch, kind uint16) record.NormalRef {
	key := record.Launch{Node: l.Node}
	r.at[key]++
	return r.ref(l, l.Node[0], r.at[key], kind)
}

func (r *random) slot(serial uint64) {
	in, origin := &r.in, r.launches[r.IntN(len(r.launches))]
	g := selection.Grant{Ref: r.frame(r.launches[0], record.NormalGrantKind), Serial: serial, Predecessor: serial - 1, Origin: origin}
	if n := len(in.Choices); n > 0 && r.one(3) {
		g.Dependencies = []record.NormalRef{in.Choices[r.IntN(n)].Ref}
	}
	in.Grants = append(in.Grants, g)
	by, commit := origin, !r.one(5)
	if r.one(6) { // the next launch declines it, by a seal of the sequencer or without one
		if by.Incarnation[1] = 2; by != origin && !r.one(3) {
			slot := record.OrderedSlot{Serial: serial}
			seal := record.LifetimeSeal{Old: origin, Successor: by, Grants: []record.NormalRef{g.Ref}, Unresolved: []record.NormalRef{g.Ref}}
			a, ok := record.AdoptionOfGrant(seal, g.Ref, record.NormalGrant{Slot: slot, OriginLaunch: origin})
			if !ok {
				panic("no adoption")
			}
			in.Adoptions = append(in.Adoptions, selection.Adoption{Grant: g.Ref, Slot: slot, By: a, Reports: []record.NormalRef{r.frame(by, record.NormalFrontierKind)}})
		}
		commit = false
	}
	if r.one(8) {
		return
	}
	fragment := r.frame(by, record.NormalFragmentKind)
	c := selection.Choice{Ref: r.frame(by, record.NormalChoiceKind), Grant: g.Ref, Commit: commit, Fragments: []record.NormalRef{fragment}}
	in.Choices = append(in.Choices, c)
	if !r.one(3) {
		in.Selections = append(in.Selections, selection.Selection{Ref: r.frame(r.launches[0], record.NormalSelectionKind), Grant: g.Ref, Choice: c.Ref, Commit: commit})
	}
	if !r.one(3) {
		in.Results = append(in.Results, selection.Result{Ref: r.frame(by, record.NormalResultKind), Grant: g.Ref})
	}
}

// closes gives the disks and the reports of all nodes, of all but the sequencer's, or of all but one other's, the owner partner or the node without a role.
func (r *random) closes(slots uint64) {
	in := &r.in
	in.Frontier = selection.Frontier{Through: slots, Basis: selection.FrontierSurvey}
	lost, beside := r.one(2), byte(r.IntN(4)) // 1 and 2 are the two others, and any other number is none
	for n := range byte(3) {
		node := record.UUID{n + 1}
		in.Admitted = append(in.Admitted, node)
		mine := r.launches[2*n : 2*n+2]
		if n == 0 && lost {
			in.Frontier.Basis = selection.FrontierLostSequencer
			in.Lost = &selection.LostSequencer{Node: node, Own: selection.OwnWrites(r.IntN(5))}
			for _, l := range mine {
				in.Excluded = append(in.Excluded, l)
				in.Equivalents = append(in.Equivalents, selection.Equivalent{Missing: l, IssuedThrough: slots, Proof: selection.FrontierLostSequencer})
			}
			continue
		}
		if n > 0 && !lost && n == beside {
			in.Frontier.Basis, in.LostPartner = selection.FrontierLostPartner, &node
			for _, l := range mine {
				in.Excluded = append(in.Excluded, l)
				in.Equivalents = append(in.Equivalents, selection.Equivalent{Missing: l, IssuedThrough: slots, Proof: selection.FrontierLostPartner})
			}
			continue
		}
		end := selection.End{Stream: r.ref(mine[0], n+1, 0, 0).Stream, First: 1, Through: r.at[record.Launch{Node: node}], Frames: r.frames(node)}
		in.Disks = append(in.Disks, selection.Disk{Node: node, Ends: []selection.End{end}, Selected: uint64(r.IntN(int(slots) + 1))})
		for _, l := range mine {
			in.Reports = append(in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: l, Reporter: mine[1], State: 3, IssuedThrough: slots}})
		}
	}
	for node, through := range r.at {
		s := r.ref(node, node.Node[0], through, record.NormalChoiceKind)
		for range 1 + r.IntN(2) {
			in.Sources = append(in.Sources, record.SourceCoverage{Stream: s.Stream, Holder: r.launches[r.IntN(6)], Through: through, Last: r.frames(node.Node)[through]})
		}
	}
	slices.SortFunc(in.Sources, func(a, b record.SourceCoverage) int { return slices.Compare(a.Stream.Origin[:], b.Stream.Origin[:]) })
}

// frames are those that the evidence has of the journal of node.
func (r *random) frames(node record.UUID) map[uint64]record.NormalRef {
	out := map[uint64]record.NormalRef{}
	add := func(refs ...record.NormalRef) {
		for _, x := range refs {
			if x.Stream.Origin == node {
				out[x.Sequence] = x
			}
		}
	}
	for _, g := range r.in.Grants {
		add(g.Ref)
	}
	for _, c := range r.in.Choices {
		add(append(c.Fragments, c.Ref)...)
	}
	for _, s := range r.in.Selections {
		add(s.Ref)
	}
	for _, x := range r.in.Results {
		add(x.Ref)
	}
	for _, a := range r.in.Adoptions {
		add(a.Reports...)
	}
	return out
}

// drops takes one of list away, or gives it twice, or puts another one in its place.
func drops[T any](r *random, list []T) []T {
	if len(list) == 0 {
		return list
	}
	i, j := r.IntN(len(list)), r.IntN(len(list))
	out := slices.Clone(list)
	switch r.IntN(3) {
	case 0:
		return slices.Delete(out, i, i+1)
	case 1:
		return slices.Insert(out, j, list[i])
	}
	out[i] = list[j]
	return out
}

// breaks changes one thing.
func (r *random) breaks() {
	in := &r.in
	switch r.IntN(16) {
	case 0:
		in.Grants = drops(r, in.Grants)
	case 1:
		in.Choices = drops(r, in.Choices)
	case 2:
		in.Selections = drops(r, in.Selections)
	case 3:
		in.Results = drops(r, in.Results)
	case 4:
		in.Adoptions = drops(r, in.Adoptions)
	case 5:
		in.Sources = drops(r, in.Sources)
	case 6:
		in.Reports = drops(r, in.Reports)
	case 7:
		in.Disks = drops(r, in.Disks)
	case 8:
		in.Equivalents, in.Excluded = drops(r, in.Equivalents), drops(r, in.Excluded)
	case 9:
		in.Base = uint64(r.IntN(int(in.Frontier.Through) + 2))
	case 10:
		in.Frontier.Through += uint64(r.IntN(2))
	case 11, 12: // evidence of one grant goes to another one
		if n, m := len(in.Choices), len(in.Selections); n > 0 && m > 0 {
			in.Selections[r.IntN(m)].Grant = in.Grants[r.IntN(len(in.Grants))].Ref
			in.Choices[r.IntN(n)].Grant = in.Grants[r.IntN(len(in.Grants))].Ref
		}
	case 13:
		if n := len(in.Choices); n > 0 {
			c := in.Choices[r.IntN(n)]
			c.Ref.SHA256[9], c.Commit = 1, r.one(2)
			in.Choices = append(in.Choices, c)
		}
	case 14:
		in.Sources = slices.Clone(in.Sources)
		in.Sources[r.IntN(len(in.Sources))].Through = uint64(r.IntN(9))
	case 15:
		in.Origins = append(in.Origins, r.launches[r.IntN(6)])
		if n := len(in.Disks); n > 0 {
			x := in.Choices[r.IntN(len(in.Choices))].Ref
			in.Disks[r.IntN(n)].Statements = []selection.Statement{{Stream: x.Stream, Through: uint64(r.IntN(40)), Frame: &x}}
		}
	}
}

// The index of Select changes no field of any decision: random histories, whole and broken, against the walk through
// everything for each slot (squaretest).
func TestSelectIsTheSameAsSlotBySlot(t *testing.T) {
	ready, partner, seen := 0, 0, map[selection.Reason]int{}
	for seed := range uint64(6000) {
		r := newRandom(seed)
		slots := uint64(1 + r.IntN(9))
		for k := range slots {
			r.slot(k + 1)
		}
		if len(r.in.Choices) == 0 {
			continue
		}
		r.closes(slots)
		for range r.IntN(4) {
			if r.breaks(); len(r.in.Grants)*len(r.in.Choices)*len(r.in.Sources) == 0 {
				break
			}
		}
		d := squaretest.Same(t, r.in)
		if d.Ready() {
			if ready++; r.in.LostPartner != nil {
				partner++
			}
		}
		for _, b := range d.Blocks {
			seen[b.Reason]++
		}
	}
	t.Logf("%d with a cut, %d of them without the disk of the partner; blocks: %v", ready, partner, seen)
	if ready < 200 || partner < 50 || len(seen) < 7 { // no disk here has a mark, so doubtful-disk can be missing
		t.Fatal("the histories do not reach every answer")
	}
}
