package barrier

import (
	"encoding/hex"
	"sort"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

var stepPhases = []string{"REQUESTED", "GATED", "CUT", "PINNED", "HELD", "RELEASED"}

// Status reports a set's state. It is an observation: it opens no gate and
// releases no pin. Waiting and the remaining deadline are known only for the
// running barrier; after a restart every set is terminal. Pinned reports
// the pin rule (the CUT record is the pins' source), not the Pinner's table:
// right after CUT it is true even if SetPins has not succeeded yet.
func (m *Machine) Status(set record.UUID) (admin.SnapshotBarrierStatus, error) {
	st := m.sets[set]
	if st == nil {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseUnknownSet, "set %s", set)
	}
	s := admin.SnapshotBarrierStatus{Set: set.String(), AllowlistSHA256: hex.EncodeToString(st.requested.Allowlist[:]), Phase: stepPhases[st.step], Step: admin.SnapshotSteps[st.step],
		Pinned: len(snapshot.Pins(st.cut, st.release)) > 0, ReleasePending: st.releasePending(), Waiting: []admin.SnapshotWaiting{}}
	if st.cut != nil {
		s.CheckpointSHA256 = ptrTo(hex.EncodeToString(st.cut.Checkpoint[:]))
	}
	if st.terminal != nil {
		s.Phase = st.terminal.Phase.String()
		s.Outcome = ptrTo("CAPTURED")
		if st.terminal.Phase == snapshot.PhaseAborted {
			s.Outcome, s.AbortReason = ptrTo("INCOMPLETE"), ptrTo(st.terminal.Reason.String())
		}
		return s, nil
	}
	if a := m.active; a != nil && a.set == set {
		s.Waiting = m.waiting(a)
		s.DeadlineRemainingMS = m.remaining(a)
	}
	return s, nil
}

func (m *Machine) waiting(a *active) []admin.SnapshotWaiting {
	out := []admin.SnapshotWaiting{}
	for k, e := range a.entries {
		if _, ok := a.st.acks[k]; !ok {
			out = append(out, admin.SnapshotWaiting{Node: e.Node, Dataset: e.Dataset})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Node+"\x00"+out[i].Dataset < out[j].Node+"\x00"+out[j].Dataset
	})
	return out
}

func (m *Machine) remaining(a *active) *uint64 {
	req := a.st.requested
	limit := req.CutMS
	switch a.st.step {
	case stepRequested:
		limit = req.GateMS
	case stepHeld:
		limit = req.HoldMS
	}
	left := time.Duration(limit)*time.Millisecond - (m.cfg.Now() - a.start)
	return ptrTo(uint64(max(left, 0).Milliseconds()))
}
