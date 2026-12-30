package verify

import (
	"bytes"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// checkSlot checks the one-slot sub-graph the way record.VerifyNormalGraph
// links it, without following the predecessor chain, plus the trusted-cut
// edge. Every frame it touches is loaded through facts, so exact bytes are
// hash-checked and then bound to the grant's operation and history.
func (v *Verifier) checkSlot(g logicalview.Stage, e logicalview.Evidence, f *facts) error {
	if err := checkCutEdge(g, f.grant); err != nil {
		return err
	}
	if err := v.checkVolumes(g, f.selection); err != nil {
		return err
	}
	if err := checkFragment(f); err != nil {
		return err
	}
	if err := checkPrepared(g, f); err != nil {
		return err
	}
	result, err := checkResult(g, e, f)
	if err != nil {
		return err
	}
	if err := checkAcceptanceLinks(g, e.Acceptances, result, f); err != nil {
		return err
	}
	if err := checkDependencies(g, f); err != nil {
		return err
	}
	for _, r := range f.loaded {
		if r.Operation != f.grant.Operation || !sameHistory(r.Stream, f.grant.Origin) {
			return reject(fsapi.Invalid, "slot frame bound to another operation or history")
		}
	}
	return nil
}

// checkDependencies resolves, one hop, every dependency ref a slot frame
// names (grant and acceptance Dependencies) to hash-checked bytes, retained
// or owned through Stage.Dependencies. The grant's dependencies must also be
// pinned by the stage: logicalview stages carry actual replay bytes, never
// fetch promises. Missing bytes are UNAVAILABLE, never absence.
func checkDependencies(g logicalview.Stage, f *facts) error {
	for _, ref := range f.grant.Dependencies {
		if !slices.ContainsFunc(g.Dependencies, func(d logicalview.Dependency) bool { return d.Ref == ref }) {
			return reject(fsapi.Unavailable, "grant dependency not pinned by the stage")
		}
	}
	refs := slices.Clone(f.grant.Dependencies)
	for _, r := range f.loaded {
		if a, ok := r.Payload.(record.MemoryAcceptance); ok {
			refs = append(refs, a.Dependencies...)
		}
	}
	for _, ref := range refs {
		raw, ok := f.lookup(ref)
		if !ok {
			return reject(fsapi.Unavailable, "missing creator bytes for a slot dependency")
		}
		if got, err := record.NormalReference(raw); err != nil || got != ref {
			return reject(fsapi.Invalid, "slot dependency bytes differ from reference")
		}
	}
	return nil
}

// checkCutEdge requires every grant cut to name the trusted predecessor. An
// older cut would need frames behind the trusted cut, which are not retained.
func checkCutEdge(g logicalview.Stage, grant record.NormalGrant) error {
	for _, cut := range grant.Cuts {
		if g.Previous == nil || cut.Selected != *g.Previous {
			return reject(fsapi.Unsupported, "grant cut is not the trusted predecessor")
		}
	}
	return nil
}

// checkVolumes requires the selection to name the origin volume and only
// closure members of the installed authority.
func (v *Verifier) checkVolumes(g logicalview.Stage, s record.SlotSelection) error {
	if !slices.Contains(s.Volumes, g.Origin.Volume) {
		return reject(fsapi.Invalid, "selection missing the origin volume")
	}
	for _, volume := range s.Volumes {
		if !slices.ContainsFunc(v.authority.Volumes, func(m record.NormalVolume) bool { return m.Volume == volume }) {
			return reject(fsapi.Invalid, "selection names a foreign volume")
		}
	}
	return nil
}

// checkFragment requires a complete origin-local copy of the grant written
// before the choice, by the launch of the grant or by the one that made the
// choice (checkSuccessor). Every listed fragment must be present.
func checkFragment(f *facts) error {
	found := false
	for _, ref := range f.choice.Fragment {
		var part record.OriginFragment
		if err := f.decode(ref, &part); err != nil {
			return err
		}
		original, err := record.NormalReference(part.GrantBytes)
		found = found || err == nil && original == f.selection.Grant && (ref.Creator == f.grant.OriginLaunch || ref.Creator == f.selection.Choice.Creator) && ref.Stream == f.grant.Origin && ref.Sequence < f.selection.Choice.Sequence
	}
	if !found {
		return reject(fsapi.Invalid, "choice without a complete origin-local grant fragment")
	}
	return nil
}

// checkPrepared binds a COMMIT's PREPARED_ACCEPT to M and this grant.
func checkPrepared(g logicalview.Stage, f *facts) error {
	if f.choice.Prepared == nil {
		return nil
	}
	var prepared record.MemoryAcceptance
	if err := f.decode(*f.choice.Prepared, &prepared); err != nil {
		return err
	}
	if prepared.Phase != phasePrepared || prepared.Grant != f.selection.Grant || f.choice.Prepared.Creator != g.Recipient {
		return reject(fsapi.Invalid, "choice names a foreign PREPARED_ACCEPT")
	}
	return nil
}

// checkResult binds optional result bytes to the selection and the grant's
// fixed value (NoEffectResult for NO_EFFECT). It returns the result ref.
func checkResult(g logicalview.Stage, e logicalview.Evidence, f *facts) (*record.NormalRef, error) {
	if len(e.Result) == 0 {
		return nil, nil
	}
	ref, err := record.NormalReference(e.Result)
	if err != nil {
		return nil, reject(fsapi.Invalid, "result bytes do not decode")
	}
	var result record.NormalResult
	if err := f.decode(ref, &result); err != nil {
		return nil, err
	}
	expected := f.grant.Result
	if e.NoEffect {
		expected = f.grant.NoEffectResult
	}
	if result.Grant != f.selection.Grant || result.Selected != e.Selected || ref.Stream != g.Origin || !sameResult(result.Value, expected) {
		return nil, reject(fsapi.Invalid, "result differs from the selection or the grant's fixed value")
	}
	return &ref, nil
}

// checkAcceptanceLinks binds every acceptance to this grant, slot, origin and
// recipient, and its target to the phase's frame in this slot.
func checkAcceptanceLinks(g logicalview.Stage, refs []record.NormalRef, result *record.NormalRef, f *facts) error {
	s := f.selection
	for _, ref := range refs {
		var a record.MemoryAcceptance
		if err := f.decode(ref, &a); err != nil {
			return err
		}
		if a.Grant != s.Grant || a.Slot != g.Slot || a.Origin != g.Origin || a.Recipient != g.Recipient {
			return reject(fsapi.Invalid, "acceptance bound to another grant, slot, origin or recipient")
		}
		valid := false
		switch a.Phase {
		case phasePrepared:
			valid = a.Target == s.Grant
		case phaseChoice:
			valid = a.Target == s.Choice
		case phaseResult:
			valid = result != nil && a.Target == *result
		}
		if !valid || ref == s.Acceptance && a.Phase != phaseChoice {
			return reject(fsapi.Invalid, "acceptance target differs from its phase's frame")
		}
	}
	return nil
}

func sameHistory(a, b record.OriginStream) bool {
	return a.Cluster == b.Cluster && a.Volume == b.Volume && a.Generation == b.Generation && a.Configuration == b.Configuration && a.Epoch == b.Epoch
}

func sameResult(a, b record.GrantResult) bool {
	return a.Code == b.Code && a.AcceptedBytes == b.AcceptedBytes && slices.Equal(a.Objects, b.Objects) && bytes.Equal(a.Data, b.Data)
}
