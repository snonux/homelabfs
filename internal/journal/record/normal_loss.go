package record

import "slices"

// validateLossRecovery checks the context-free kind-19 rules: the namespace is
// the new generation's, and every excluded, uncertain and preserved stream
// belongs to an older generation. Uncertain refs are grants, and a preserved
// copy names its Last exactly when it holds a prefix, at Through in its own
// stream. Volume uniqueness of Cuts is the wire sort rule.
func validateLossRecovery(v NormalLossRecovery) error {
	valid := v.Namespace.Generation == v.NewGeneration
	for _, s := range v.Excluded {
		valid = valid && s.Stream.Generation != v.NewGeneration
	}
	for _, r := range v.Uncertain {
		valid = valid && r.Kind == NormalGrantKind && r.Stream.Generation != v.NewGeneration
	}
	for _, p := range v.Preserved {
		valid = valid && p.Stream.Generation != v.NewGeneration && (p.Last != nil) == (p.Through > 0)
		valid = valid && (p.Last == nil || p.Last.Stream == p.Stream && p.Last.Sequence == p.Through)
	}
	if !valid {
		return failure("normal loss recovery generation/ref invariant")
	}
	return nil
}

// lossContext binds kind 19 to its record: the record's stream is of the new
// generation and the record is the one directly after the stream's first
// OriginOpen (which is at sequence 1, see normalRecordContext).
func lossContext(r NormalRecord, p NormalLossRecovery) error {
	if r.Stream.Generation != p.NewGeneration || r.Sequence != 2 {
		return failure("normal loss recovery stream/position binding")
	}
	return nil
}

// VerifyNormalLoss applies the kind-19 graph rules with the new and every
// predecessor authority as explicit inputs (the LifetimeSeal pattern). open
// must be the stream's first OriginOpen (sequence 1, no predecessor) and frame
// the kind-19 record directly after it in the same stream. The creator is the
// new authority's Sequencer; the new authority's recovery generation and every
// volume generation equal NewGeneration and its closure is Closure; every
// Predecessors hash names a supplied authority of another recovery
// generation; every cut's slot authority is in Predecessors; every volume's
// epoch exceeds that of each supplied predecessor. It proves byte shape, never
// approval, exclusion or preservation.
func VerifyNormalLoss(open, frame []byte, successor NormalAuthority, predecessors []NormalAuthority) (NormalLossRecovery, error) {
	o, err := DecodeNormal(open)
	if err != nil {
		return NormalLossRecovery{}, err
	}
	r, err := DecodeNormal(frame)
	if err != nil {
		return NormalLossRecovery{}, err
	}
	p, ok := r.Payload.(NormalLossRecovery)
	if !ok {
		return NormalLossRecovery{}, failure("normal loss graph: not a loss recovery frame")
	}
	if op, ok := o.Payload.(OriginOpen); !ok || op.Previous != nil || o.Stream != r.Stream || o.Sequence != 1 || o.Creator != r.Creator {
		return NormalLossRecovery{}, failure("normal loss graph: not directly after the stream's first open")
	}
	if err := lossAuthority(r, p, successor); err != nil {
		return NormalLossRecovery{}, err
	}
	if err := lossPredecessors(p, predecessors); err != nil {
		return NormalLossRecovery{}, err
	}
	if err := lossEpochs(successor, predecessors); err != nil {
		return NormalLossRecovery{}, err
	}
	return p, nil
}

// lossEpochs keeps a volume's epochs rising across recovery generations. The
// snapshot book orders the decisions of two sequencers by epoch alone.
func lossEpochs(successor NormalAuthority, predecessors []NormalAuthority) error {
	for _, v := range successor.Volumes {
		for _, a := range predecessors {
			for _, old := range a.Volumes {
				if old.Volume == v.Volume && old.Epoch >= v.Epoch {
					return failure("normal loss graph: new epoch does not exceed a predecessor's")
				}
			}
		}
	}
	return nil
}

func lossAuthority(r NormalRecord, p NormalLossRecovery, a NormalAuthority) error {
	valid := r.Creator == a.Sequencer && a.RecoveryGeneration == p.NewGeneration && a.Closure == p.Closure
	for _, v := range a.Volumes {
		valid = valid && v.Generation == p.NewGeneration
	}
	if !valid {
		return failure("normal loss graph: new authority/creator/generation binding")
	}
	return nil
}

func lossPredecessors(p NormalLossRecovery, predecessors []NormalAuthority) error {
	known := map[Hash]bool{}
	for _, a := range predecessors {
		h, err := NormalAuthorityHash(a)
		if err != nil {
			return err
		}
		known[h] = a.RecoveryGeneration != p.NewGeneration
	}
	for _, h := range p.Predecessors {
		if !known[h] {
			return failure("normal loss graph: predecessor authority not supplied or of the new generation")
		}
	}
	for _, c := range p.Cuts {
		if !slices.Contains(p.Predecessors, c.Selected.Slot.Authority) {
			return failure("normal loss graph: cut slot authority is not a predecessor")
		}
	}
	return nil
}

// LossExcludes reports whether ref lies inside one of the loss's excluded
// suffixes: same stream, sequence above After.
func LossExcludes(l NormalLossRecovery, ref NormalRef) bool {
	for _, s := range l.Excluded {
		if s.Stream == ref.Stream && ref.Sequence > s.After {
			return true
		}
	}
	return false
}

// VerifyLossLineage refuses any graph of the new lineage that holds a frame
// from an excluded suffix, which is how normal rejoin and catch-up cannot
// import it.
func VerifyLossLineage(l NormalLossRecovery, refs []NormalRef) error {
	for _, ref := range refs {
		if LossExcludes(l, ref) {
			return failure("normal loss lineage: frame from an excluded suffix")
		}
	}
	return nil
}
