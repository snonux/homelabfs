package record

// validatePlacementTransition checks the context-free kind-28 rules: the
// profile's optional fields, distinct roles, the boundary under the
// predecessor and A, and the promise and readiness refs of the required
// instances.
func validatePlacementTransition(v PlacementTransition) error {
	valid := v.Sequencer.Node != v.Partner.Node && v.Successor != v.Predecessor && placementProfileShape(v)
	if v.Target != nil {
		valid = valid && v.Target.Node != v.Sequencer.Node && v.Target.Node != v.Partner.Node
	}
	if v.Move != nil {
		valid = valid && v.Target != nil && v.Move.Leaving != v.Sequencer.Node && v.Move.Leaving != v.Partner.Node && v.Move.Leaving != v.Target.Node
		valid = valid && boundaryHas(v.Boundary, v.Move.Volume)
	}
	for _, c := range v.Boundary {
		s := c.Selected.Slot
		valid = valid && s.Authority == v.Predecessor && s.Sequencer == v.Sequencer && s.Serial <= v.IssuedThrough
	}
	valid = valid && placementPromisesShape(v)
	if v.Readiness != nil {
		valid = valid && v.Readiness.Kind == NormalPlacementReadinessKind && v.Readiness.Creator == *v.Target
	}
	if !valid {
		return failure("normal placement transition profile/role/ref invariant")
	}
	return nil
}

// placementProfileShape: MOVE has Target, Move and Readiness; ADMIT has only
// Target; REINSTALL has none of them and supersedes at least one attempt. A
// move or admit never supersedes a stuck placement attempt.
func placementProfileShape(v PlacementTransition) bool {
	target, move, ready := v.Target != nil, v.Move != nil, v.Readiness != nil
	switch v.Profile {
	case PlacementMove:
		return target && move && ready && len(v.Supersedes) == 0
	case PlacementAdmit:
		return target && !move && !ready && len(v.Supersedes) == 0
	case PlacementReinstall:
		return !target && !move && !ready && len(v.Supersedes) > 0
	}
	return false
}

// placementPromisesShape: one kind-13 promise per required instance, exactly
// A and B plus D when a target exists (I8 of the joint admission section).
func placementPromisesShape(v PlacementTransition) bool {
	want := []Launch{v.Sequencer, v.Partner}
	if v.Target != nil {
		want = append(want, *v.Target)
	}
	if len(v.Promises) != len(want) {
		return false
	}
	for _, launch := range want {
		found := 0
		for _, p := range v.Promises {
			if p.Kind == NormalPromiseKind && p.Creator == launch {
				found++
			}
		}
		if found != 1 {
			return false
		}
	}
	return true
}

func boundaryHas(cuts []NormalCut, volume UUID) bool {
	for _, c := range cuts {
		if c.Volume == volume {
			return true
		}
	}
	return false
}

// validatePlacementReadiness checks the context-free kind-29 rules: both cuts
// are of Volume under the predecessor and one sequencer, and c0 <= b.
func validatePlacementReadiness(v PlacementReadiness) error {
	b, t := v.Base.Selected.Slot, v.Through.Selected.Slot
	valid := v.Base.Volume == v.Volume && v.Through.Volume == v.Volume && b.Authority == v.Predecessor && t.Authority == v.Predecessor
	valid = valid && b.Sequencer == t.Sequencer && b.Serial <= t.Serial
	if !valid {
		return failure("normal placement readiness cut invariant")
	}
	return nil
}

// placementContext binds a placement record to its creator header: kind 28
// is created by A or B only. Kind 29's creator binding to the target is a
// graph rule (VerifyPlacementTransition).
func placementContext(r NormalRecord) error {
	if p, ok := r.Payload.(PlacementTransition); ok && r.Creator != p.Sequencer && r.Creator != p.Partner {
		return failure("normal placement transition creator is neither sequencer nor partner")
	}
	return nil
}
