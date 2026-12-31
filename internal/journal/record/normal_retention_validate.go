package record

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"
)

// knownNormalKind reports whether kind names a defined HFSNREC record kind.
// NormalRef.Kind's wire range covers 1..53; the holes 16, 20..23, 27, 30, 31
// and 36..39 stay unknown until a task defines them (EM20 defined 28/29, SN21 40-53, r15 34/35).
func knownNormalKind(kind uint16) bool {
	return kind >= NormalOpen && kind <= NormalLifetimeSealKind || transitionKind(kind) || kind == NormalLossRecoveryKind || kind == NormalSourceReleaseKind || kind == NormalReplicaPolicyKind || snapshotKind(kind) || placementKind(kind) || txnKind(kind) || kind == NormalPartnerKeptKind || kind == NormalSequencerJournalsKind
}

// KnownNormalKind reports whether kind names a defined HFSNREC record kind,
// so callers outside this package follow new kinds as their codecs land.
func KnownNormalKind(kind uint16) bool { return knownNormalKind(kind) }

// normalKinds lists every defined record kind in tag order.
func normalKinds() []uint16 {
	out := []uint16{}
	for kind := NormalOpen; kind <= TxnCompleteKind; kind++ {
		if knownNormalKind(kind) {
			out = append(out, kind)
		}
	}
	return out
}

func validCategoryFloor(v CategoryFloor) bool {
	return (v.State == FloorAt) == (v.Floor != 0)
}

// validateSourceRelease checks the context-free release rules: Last is the
// exact ref at Through in the released stream, and all eleven floors (one per
// category, sorted by the wire rule) are known and above Through.
func validateSourceRelease(v SourceRelease) error {
	valid := v.Last.Stream == v.Stream && v.Last.Sequence == v.Through && len(v.Floors) == RetentionCategories
	for i, floor := range v.Floors {
		valid = valid && floor.Category == uint16(i+1) && floor.State != FloorUnknown && (floor.State == FloorNone || floor.Floor > v.Through)
	}
	if !valid {
		return failure("normal source release ref/floor invariant")
	}
	return nil
}

// validateReplicaPolicy checks the context-free policy rules. Previous is
// absent exactly for a first frame (serial 1, not REASSERT); a REASSERT of a
// serial-1 policy keeps serial 1 and names its predecessor. The serial step
// and REASSERT field equality are chain rules (VerifyReplicaPolicyChain).
func validateReplicaPolicy(v ReplicaPolicy) error {
	first := v.Serial == 1 && v.Reason != PolicyReasonReassert
	valid := (v.Previous == nil) == first && (v.Previous == nil || v.Previous.Kind == NormalReplicaPolicyKind)
	baseline := v.Policy == PolicyBaselineRequired
	valid = valid && (v.Checkpoint != nil) == baseline && (len(v.Suffix) > 0) == baseline
	if !valid {
		return failure("normal replica policy chain/baseline invariant")
	}
	return nil
}

// retentionContext binds an RC05 payload to its record stream.
func retentionContext(r NormalRecord) error {
	switch p := r.Payload.(type) {
	case SourceRelease:
		if p.Stream.Volume != r.Stream.Volume || p.Stream == r.Stream && r.Sequence <= p.Through {
			return failure("normal source release stream binding")
		}
	case ReplicaPolicy:
		if p.Volume != r.Stream.Volume {
			return failure("normal replica policy volume binding")
		}
	}
	return nil
}

// VerifyReplicaPolicyChain checks one complete (volume, replica) policy chain,
// oldest frame first, and returns its latest record. sequencers maps each
// admissible authority hash to that authority's sequencer launch; every frame
// must be created by the sequencer of the authority it names. Each frame names
// the previous frame exactly; REASSERT keeps the serial and every policy field
// (Policy, Approval, Checkpoint, Suffix), any other reason raises the serial by
// one. It proves chain shape only, not durability or that the chain is the
// newest one.
func VerifyReplicaPolicyChain(chain [][]byte, sequencers map[Hash]Launch) (NormalRecord, error) {
	var prev NormalRecord
	var prevRef NormalRef
	for i, data := range chain {
		r, err := DecodeNormal(data)
		if err != nil {
			return NormalRecord{}, err
		}
		p, ok := r.Payload.(ReplicaPolicy)
		if !ok {
			return NormalRecord{}, failure("replica policy chain: not a policy frame")
		}
		if seq, ok := sequencers[p.Authority]; !ok || r.Creator != seq {
			return NormalRecord{}, failure("replica policy chain: creator is not the authority's sequencer")
		}
		if i == 0 && p.Previous != nil {
			return NormalRecord{}, failure("replica policy chain: does not start at its first frame")
		}
		if i > 0 {
			if err := policyStep(prev.Payload.(ReplicaPolicy), prevRef, p); err != nil {
				return NormalRecord{}, err
			}
		}
		prev, prevRef = r, NormalRef{r.Stream, r.Sequence, r.Creator, NormalReplicaPolicyKind, sha256.Sum256(data)}
	}
	if len(chain) == 0 {
		return NormalRecord{}, failure("replica policy chain: empty")
	}
	return prev, nil
}

func policyStep(old ReplicaPolicy, oldRef NormalRef, p ReplicaPolicy) error {
	if p.Previous == nil || *p.Previous != oldRef || p.Volume != old.Volume || p.Replica != old.Replica {
		return failure("replica policy chain: predecessor/volume/replica mismatch")
	}
	if p.Reason != PolicyReasonReassert {
		if p.Serial != old.Serial+1 {
			return failure(fmt.Sprintf("replica policy chain: serial %d after %d", p.Serial, old.Serial))
		}
		return nil
	}
	same := p.Serial == old.Serial && p.Policy == old.Policy && p.Approval == old.Approval && slices.Equal(p.Suffix, old.Suffix)
	same = same && (p.Checkpoint == nil) == (old.Checkpoint == nil) && (p.Checkpoint == nil || bytes.Equal(p.Checkpoint[:], old.Checkpoint[:]))
	if !same {
		return failure("replica policy chain: REASSERT changes a policy field")
	}
	return nil
}
