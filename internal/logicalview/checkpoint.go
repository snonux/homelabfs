package logicalview

import (
	"bytes"
	"cmp"
	"context"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

// CheckpointState is the state a closure checkpoint at cut has to carry: the
// recovery state with cut as its only version, and every vector that comes
// from a map in ascending order. It requires a settled view whose selected and
// visible version is cut: an open candidate or a pinned version belongs to no
// single cut, so either refuses with fsapi.Busy. The images are shared and
// must not be modified; versions are immutable, so the caller may encode them
// after its gate opened again.
func (s *Store) CheckpointState(ctx context.Context, cut record.SelectedRef) (RecoveryState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return RecoveryState{}, err
	}
	switch {
	case s.closed:
		return RecoveryState{}, fsapi.Unavailable
	case s.pending != nil || s.pinCount > 0:
		return RecoveryState{}, fsapi.Busy
	case s.selected != s.visible || !sameCut(s.visible.cut, &cut):
		return RecoveryState{}, fsapi.Stale
	}
	state := s.recoveryState()
	state.Versions, state.Selected, state.Visible = []RecoveryVersion{recoveryVersion(s.visible)}, 0, 0
	state.Versions[0].Cut = cloneCut(&cut)
	state.Sources, state.Frontiers = cloneSources(state.Sources), cloneFrontiers(state.Frontiers)
	for i, c := range state.Claims {
		state.Claims[i] = cloneClaim(c)
	}
	slices.SortFunc(state.Versions[0].Images, func(a, b storage.Snapshot) int { return compareID(a.Image.Volume, b.Image.Volume) })
	slices.SortFunc(state.Claims, func(a, b Claim) int { return compareID(a.Stage.Claim, b.Stage.Claim) })
	slices.SortFunc(state.Identities, func(a, b RecoveryIdentity) int { return compareID(a.ID, b.ID) })
	slices.SortFunc(state.Allocations, func(a, b RecoveryAllocation) int { return compareObject(a.Object, b.Object) })
	slices.SortFunc(state.Used, compareObject)
	slices.SortFunc(state.Handles, func(a, b RecoveryHandle) int { return cmp.Compare(a.ID, b.ID) })
	return state, nil
}

func compareID(a, b fsapi.UUID) int { return bytes.Compare(a[:], b[:]) }

func compareObject(a, b fsapi.ObjectID) int {
	return cmp.Or(compareID(a.Home, b.Home), compareID(a.Allocation, b.Allocation))
}
