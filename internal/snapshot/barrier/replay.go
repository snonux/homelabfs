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

func (m *Machine) replay(e Entry) error {
	switch e.Kind {
	case snapshot.BarrierKind:
		b, err := snapshot.DecodeBarrier(e.Body)
		if err != nil {
			return err
		}
		return m.applyBarrier(e.Ref, b)
	case snapshot.HoldAckKind:
		a, err := snapshot.DecodeHoldAck(e.Body)
		if err != nil {
			return err
		}
		return m.applyAck(e.Ref, a, [32]byte{})
	case snapshot.ReleaseKind:
		r, err := snapshot.DecodeRelease(e.Body)
		if err != nil {
			return err
		}
		return m.applyRelease(e.Ref, r)
	default:
		return fmt.Errorf("unknown kind %d", e.Kind)
	}
}

// applyBarrier enforces the per-set chain: one REQUESTED, every later record
// links to the previous one and repeats its REQUESTED values, CUT once and
// only directly after REQUESTED, RELEASED only after CUT with exactly the
// recorded hold-acks, and nothing after a terminal record.
func (m *Machine) applyBarrier(ref record.NormalRef, b snapshot.Barrier) error {
	if b.Closure != m.cfg.Authority.Closure {
		return errors.New("kind 24 of another closure")
	}
	st := m.sets[b.Set]
	if b.Phase == snapshot.PhaseRequested {
		if st != nil {
			return errors.New("second REQUESTED for a set")
		}
		m.sets[b.Set] = &setState{requested: b, last: ref, acks: map[ackKey]ackState{}}
		return nil
	}
	if st == nil || st.terminal != nil || *b.Previous != st.last || !sameRequest(st.requested, b) {
		return errors.New("kind 24 chain: unknown set, after terminal, wrong Previous or changed request values")
	}
	switch b.Phase {
	case snapshot.PhaseCut:
		if st.cut != nil { // acks need a CUT, so st.last is the REQUESTED record
			return errors.New("second CUT for a set")
		}
		st.cut, st.cutRef, st.step = &b, ptrTo(ref), stepPinned
	case snapshot.PhaseReleased:
		if st.cut == nil || !sameAcks(st, b.Acks) {
			return errors.New("RELEASED without CUT or with other acks")
		}
		st.terminal, st.step = &b, stepReleased
	case snapshot.PhaseAborted:
		st.terminal = &b
	}
	st.last = ref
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
	// Kind 26 never moves st.last, so after the terminal kind 24 st.last
	// names it.
	if st == nil || st.terminal == nil || r.Barrier != st.last {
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
	if r.Mode == snapshot.ModeRetire && (st.replace == nil || *r.Previous != *st.replace) {
		return errors.New("RETIRE without the set's REPLACE")
	}
	if r.Mode == snapshot.ModeReplace {
		st.replace = ptrTo(ref)
	}
	st.release = &r
	return nil
}
