package placement

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Reserved is one member's reserved successor history from the attempt's D2
// reservation.
type Reserved struct {
	Volume        record.UUID
	Epoch         uint64
	Configuration record.UUID
}

// Successor is the I1 rule: the predecessor with every member at its
// reserved epoch and configuration, and R'(V) = R(V) - X + D for a move,
// S' = S ∪ {D} for an admit, or S and R unchanged for a re-install. A and B
// never change.
func Successor(pred record.NormalAuthority, p Plan, reserved []Reserved) (record.NormalAuthority, error) {
	s := pred
	s.Admitted = slices.Clone(pred.Admitted)
	s.Volumes = slices.Clone(pred.Volumes)
	s.FenceLineage = slices.Clone(pred.FenceLineage)
	for i := range s.Volumes {
		v := &s.Volumes[i]
		j := slices.IndexFunc(reserved, func(r Reserved) bool { return r.Volume == v.Volume })
		if j < 0 || reserved[j].Epoch <= v.Epoch || !reserved[j].Configuration.Valid() {
			return s, fmt.Errorf("placement: no reserved successor history for volume %s", v.Volume)
		}
		v.Epoch, v.Configuration = reserved[j].Epoch, reserved[j].Configuration
		v.Replicas = slices.Clone(v.Replicas)
		if p.Profile == record.PlacementMove && v.Volume == p.Volume {
			if slices.Contains(v.Replicas, p.Target) {
				return s, refuse(ReasonTargetInR)
			}
			if !slices.Contains(v.Replicas, p.Leaving) {
				return s, refuse(ReasonLeavingNotInR)
			}
			v.Replicas = sortedSet(append(slices.DeleteFunc(v.Replicas, func(n record.UUID) bool { return n == p.Leaving }), p.Target))
		}
	}
	if len(reserved) != len(s.Volumes) {
		return s, fmt.Errorf("placement: reservation covers %d volumes, closure has %d", len(reserved), len(s.Volumes))
	}
	if p.Profile == record.PlacementAdmit {
		if slices.Contains(s.Admitted, p.Target) {
			return s, refuse(ReasonAdmitted)
		}
		s.Admitted = sortedSet(append(s.Admitted, p.Target))
	}
	return s, nil
}

func sortedSet(ids []record.UUID) []record.UUID {
	slices.SortFunc(ids, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(ids)
}

// InR reports that node is in R of every closure member: the eligibility
// rule for A', B' and a kz3 handoff target.
func InR(a record.NormalAuthority, node record.UUID) bool {
	for _, v := range a.Volumes {
		if !slices.Contains(v.Replicas, node) {
			return false
		}
	}
	return len(a.Volumes) > 0
}

// CheckPair refuses a prospective pair unless both nodes are distinct
// members of the installed R of every closure member: two arbitrary
// reachable nodes never form an authorized pair.
func CheckPair(a record.NormalAuthority, x, y record.UUID) error {
	if x == y || !InR(a, x) || !InR(a, y) {
		return refuse(ReasonNotInR)
	}
	return nil
}

// CheckHandoff refuses a kz3 handoff while a controller attempt is live for
// the closure, and a target that is not in R of every member.
func CheckHandoff(a record.NormalAuthority, target record.UUID, live []Live) error {
	if len(live) != 0 {
		return refuse(ReasonLive)
	}
	if !InR(a, target) {
		return refuse(ReasonNotInR)
	}
	return nil
}

// RecoverySources is the nodes whose durable copy of volume may be a
// recovery source under a: exactly R(volume). A catching-up D outside it,
// with or without staged bytes, is never one.
func RecoverySources(a record.NormalAuthority, volume record.UUID) []record.UUID {
	for _, v := range a.Volumes {
		if v.Volume == volume {
			return slices.Clone(v.Replicas)
		}
	}
	return nil
}
