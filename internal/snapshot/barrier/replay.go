package barrier

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Last steps a set reached, as status reports them.
const (
	stepRequested = iota // B0
	stepGated            // B1
	stepCut              // B2
	stepPinned           // B3
	stepHeld             // B4
	stepReleased         // B5
)

// chain is what one REQUESTED record started: the kind 24 records that link
// back to it.
type chain struct {
	root       kept
	cuts, ends []kept
}

type kept struct {
	ref record.NormalRef
	b   snapshot.Barrier
}

// rank says which chain of a set counts. A terminal record or, without one,
// the latest decision always settles it: that end may have been reported.
// Before either, nothing was, and the chain that got furthest counts.
func (c *chain) rank(decided *record.NormalRef) int {
	switch {
	case len(c.ends) > 0:
		return 3
	case decided != nil && (*decided == c.root.ref || slices.ContainsFunc(c.cuts, func(k kept) bool { return k.ref == *decided })):
		return 2
	case len(c.cuts) > 0:
		return 1
	}
	return 0
}

// replay applies records gathered from the streams of several sequencers, in
// any order. The chain rules bind the records of one set to each other, not
// to their positions.
func (m *Machine) replay(entries []Entry) error {
	barriers := map[record.NormalRef]snapshot.Barrier{}
	var order []record.NormalRef
	acks, releases := []func() error{}, [3][]func() error{}
	var lost map[record.NormalRef]bool // CUT records of chains that do not count
	for _, e := range entries {
		var err error
		switch e.Kind {
		case snapshot.BarrierKind:
			var b snapshot.Barrier
			if b, err = snapshot.DecodeBarrier(e.Body); err == nil {
				barriers[e.Ref], order = b, append(order, e.Ref)
			}
		case snapshot.HoldAckKind:
			var a snapshot.HoldAck
			if a, err = snapshot.DecodeHoldAck(e.Body); err == nil {
				acks = append(acks, func() error {
					if lost[a.Barrier] {
						return nil // of a chain that does not count
					}
					return m.applyAck(e.Ref, a, [32]byte{})
				})
			}
		case snapshot.ReleaseKind:
			var r snapshot.BackupRelease
			if r, err = snapshot.DecodeRelease(e.Body); err == nil { // REPLACE first, RETIRE last
				releases[r.Mode-1] = append(releases[r.Mode-1], func() error { return m.applyRelease(e.Ref, r) })
			}
		default:
			err = fmt.Errorf("unknown kind %d", e.Kind)
		}
		if err != nil {
			return fmt.Errorf("record %d: %w", e.Ref.Sequence, err)
		}
	}
	chains, others, err := chainsOf(order, barriers, m.decidedAfter)
	if err != nil {
		return err
	}
	lost = others
	var starts, ends []func() error // a RELEASED record is checked against the hold-acks
	for _, c := range chains {
		for _, k := range append([]kept{c.root}, c.cuts...) {
			starts = append(starts, func() error { return m.applyBarrier(k.ref, k.b) })
		}
		for _, k := range c.ends {
			ends = append(ends, func() error { return m.applyBarrier(k.ref, k.b) })
		}
	}
	for _, apply := range slices.Concat(starts, acks, ends, releases[0], releases[1], releases[2]) {
		if err := apply(); err != nil {
			return err
		}
	}
	return nil
}

// decidedAfter is the record that the decision for set follows, if one is
// known.
func (m *Machine) decidedAfter(set record.UUID) *record.NormalRef {
	if m.log == nil {
		return nil
	}
	b, err := snapshot.DecodeBarrier(m.log.Decided(set))
	if err != nil { // none; end refuses a damaged one
		return nil
	}
	return b.Previous
}

// chainsOf links every kind 24 record to its REQUESTED record and returns the
// chain of each set that counts, and the CUT records of the others. A set has
// several chains when a REQUESTED record was not known where the set was
// requested again: its sequencer was away before B had it. That is no
// contradiction, but two chains that ended differently are.
func chainsOf(order []record.NormalRef, barriers map[record.NormalRef]snapshot.Barrier, decided func(record.UUID) *record.NormalRef) (map[record.UUID]*chain, map[record.NormalRef]bool, error) {
	byRoot := map[record.NormalRef]*chain{}
	var roots []*chain
	for _, ref := range order {
		if b := barriers[ref]; b.Phase == snapshot.PhaseRequested {
			byRoot[ref] = &chain{root: kept{ref, b}}
			roots = append(roots, byRoot[ref])
		}
	}
	for _, ref := range order {
		b := barriers[ref]
		root, at := ref, b
		for steps := 0; at.Previous != nil; steps++ {
			next, ok := barriers[*at.Previous]
			if !ok || next.Set != b.Set || steps > len(order) {
				return nil, nil, fmt.Errorf("record %d of set %s: Previous names no record of the set", ref.Sequence, b.Set)
			}
			root, at = *at.Previous, next
		}
		c := byRoot[root]
		switch b.Phase {
		case snapshot.PhaseCut:
			c.cuts = append(c.cuts, kept{ref, b})
		case snapshot.PhaseReleased, snapshot.PhaseAborted:
			c.ends = append(c.ends, kept{ref, b})
		}
	}
	out, lost := map[record.UUID]*chain{}, map[record.NormalRef]bool{}
	for _, c := range roots {
		set := c.root.b.Set
		loser := out[set]
		if loser == nil {
			out[set] = c
			continue
		}
		if len(loser.ends) > 0 && len(c.ends) > 0 && loser.ends[0].b.Phase != c.ends[0].b.Phase {
			return nil, nil, fmt.Errorf("set %s ended both RELEASED and ABORTED", set)
		}
		if c.rank(decided(set)) > loser.rank(decided(set)) {
			out[set] = c // loser is the earlier one
		} else {
			loser = c
		}
		for _, k := range loser.cuts {
			lost[k.ref] = true
		}
	}
	return out, lost, nil
}

// applyBarrier enforces the per-set chain: one REQUESTED, every later record
// repeats its values, CUT once and directly after REQUESTED, RELEASED only
// after CUT with exactly the recorded hold-acks. Two sequencers may each have
// ended the set, as long as both ended it the same way.
func (m *Machine) applyBarrier(ref record.NormalRef, b snapshot.Barrier) error {
	st := m.sets[b.Set]
	if err := m.checkBarrier(st, b); err != nil {
		return err
	}
	switch b.Phase {
	case snapshot.PhaseRequested:
		m.sets[b.Set] = &setState{requested: b, first: ref, last: ref, acks: map[ackKey]ackState{}}
		return nil
	case snapshot.PhaseCut:
		st.cut, st.cutRef, st.step = &b, ptrTo(ref), stepPinned
	default:
		st.ends = append(st.ends, ref)
		if st.terminal != nil {
			return nil
		}
		st.terminal = &b
		if b.Phase == snapshot.PhaseReleased {
			st.step = stepReleased
		}
	}
	st.last = ref
	return nil
}

func (m *Machine) checkBarrier(st *setState, b snapshot.Barrier) error {
	if b.Closure != m.cfg.Authority.Closure {
		return errors.New("kind 24 of another closure")
	}
	if b.Phase == snapshot.PhaseRequested {
		if st != nil {
			return errors.New("second REQUESTED for a set")
		}
		return nil
	}
	if st == nil || !sameRequest(st.requested, b) {
		return errors.New("kind 24 chain: unknown set or changed request values")
	}
	switch b.Phase {
	case snapshot.PhaseCut:
		if st.cut != nil || st.terminal != nil || *b.Previous != st.first {
			return errors.New("CUT that does not directly follow its REQUESTED")
		}
	case snapshot.PhaseReleased:
		if st.cut == nil || *b.Previous != *st.cutRef || !sameAcks(st, b.Acks) {
			return errors.New("RELEASED that does not follow its CUT, or with other acks")
		}
	default:
		if *b.Previous != st.first && (st.cutRef == nil || *b.Previous != *st.cutRef) {
			return errors.New("ABORTED that follows no REQUESTED or CUT")
		}
	}
	if st.terminal != nil && st.terminal.Phase != b.Phase {
		return errors.New("a set ended both RELEASED and ABORTED")
	}
	return nil
}

func sameRequest(a, b snapshot.Barrier) bool {
	return a.Closure == b.Closure && a.Request == b.Request && a.Allowlist == b.Allowlist && a.Plan == b.Plan &&
		a.Authority == b.Authority && a.GateMS == b.GateMS && a.CutMS == b.CutMS && a.HoldMS == b.HoldMS
}

func sameAcks(st *setState, refs []record.NormalRef) bool {
	if len(refs) != len(st.acks) {
		return false
	}
	for _, a := range st.acks {
		if !slices.Contains(refs, a.ref) {
			return false
		}
	}
	return true
}

func (m *Machine) applyAck(ref record.NormalRef, a snapshot.HoldAck, digest [32]byte) error {
	st := m.sets[a.Set]
	if st == nil || st.terminal != nil || st.cutRef == nil || a.Barrier != *st.cutRef || a.Closure != m.cfg.Authority.Closure {
		return errors.New("kind 25 without its set's CUT, or after terminal")
	}
	k := ackKey{a.Node, a.Dataset}
	if _, dup := st.acks[k]; dup {
		return errors.New("second kind 25 for an entry")
	}
	st.acks[k] = ackState{ref: ref, digest: digest}
	st.step = stepHeld
	return nil
}

func (m *Machine) applyRelease(ref record.NormalRef, r snapshot.BackupRelease) error {
	st := m.sets[r.Set]
	if st == nil || !slices.Contains(st.ends, r.Barrier) {
		return errors.New("kind 26 without a terminal kind 24 of its set")
	}
	if st.release != nil && st.release.Mode != snapshot.ModeReplace {
		return errors.New("kind 26 after DISCARD or RETIRE")
	}
	if r.Mode == snapshot.ModeReplace && st.replace != nil {
		return errors.New("second REPLACE of a set")
	}
	if r.Mode == snapshot.ModeReplace && st.terminal.Phase != snapshot.PhaseReleased {
		return errors.New("REPLACE of a set that did not end RELEASED")
	}
	if r.Mode == snapshot.ModeDiscard && st.replace != nil {
		return errors.New("DISCARD after REPLACE")
	}
	if r.Mode == snapshot.ModeRetire && (st.replace == nil || *r.Previous != *st.replace) {
		return errors.New("RETIRE without the set's REPLACE")
	}
	if r.Mode == snapshot.ModeReplace {
		st.replace = ptrTo(ref)
	}
	st.release = &r
	return nil
}
