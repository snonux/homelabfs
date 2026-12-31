package rollback

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// Terms are what the authority of a rollback has that its plan has no other place for. With the plan they make the whole authority, so who approved
// both approved that one.
type Terms struct {
	Transition, Generation record.UUID
	RegistryRevision       uint64           // of the cluster file of the new daemons
	Epoch                  uint64           // above each that etcd and the three nodes know
	Launches               [3]record.Launch // of the new daemons: A, B, C
	View                   record.Hash      // nextview.View.Digest of what the volume begins with
}

// Authority makes the authority that begins with v. All its settings are those of the one that v is of; predecessors are the authorities that the
// rollback ends, that one among them.
func (t Terms) Authority(v *nextview.View, predecessors []record.NormalAuthority, plan record.Hash) (record.NormalAuthority, error) {
	bad := func(err error) (record.NormalAuthority, error) {
		return record.NormalAuthority{}, fmt.Errorf("rollback: the new authority: %w", err)
	}
	old := v.Old()
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		return bad(err)
	}
	if len(old.Volumes) != 1 || v.Digest() != t.View {
		return bad(fmt.Errorf("%w: these are not the files of the terms", fsapi.Stale))
	}
	lineage, known := []record.Hash{Seed(t.Transition, t.View, plan)}, false
	for _, p := range predecessors {
		h, err := record.NormalAuthorityHash(p)
		if err != nil {
			return bad(err)
		}
		if len(p.Volumes) != 1 || p.RecoveryGeneration == t.Generation || p.Volumes[0].Generation == t.Generation || p.Volumes[0].Epoch >= t.Epoch || p.RegistryRevision > t.RegistryRevision {
			return bad(fmt.Errorf("%w: authority %x is not of one volume, or has the generation, no lower epoch or a higher registry revision", fsapi.Stale, h[:6]))
		}
		lineage, known = append(lineage, h), known || h == hash
	}
	if !known {
		return bad(fmt.Errorf("%w: the authority of the files is not among those that end", fsapi.Stale))
	}
	nodes := map[record.UUID]bool{}
	for _, l := range t.Launches {
		nodes[l.Node] = true
	}
	for _, n := range old.Admitted {
		if !nodes[n] {
			return bad(fmt.Errorf("%w: node %s has no new launch", fsapi.Unsupported, n))
		}
	}
	a := old
	a.RegistryRevision, a.RecoveryGeneration, a.ManifestVersion = t.RegistryRevision, t.Generation, 1
	a.Sequencer, a.OwnerPartner, a.FenceLineage = t.Launches[0], t.Launches[1], sorted(lineage)
	a.Volumes = []record.NormalVolume{old.Volumes[0]}
	a.Volumes[0].Generation, a.Volumes[0].Configuration, a.Volumes[0].Epoch = t.Generation, record.RestoredConfiguration(old.Volumes[0].Volume, t.Generation), t.Epoch
	if _, err := record.EncodeNormalAuthority(a); err != nil {
		return bad(err)
	}
	if !record.RestoredAuthority(a) {
		return bad(fmt.Errorf("%w: epoch %d", fsapi.Invalid, t.Epoch))
	}
	return a, nil
}

// Wrote says whether stream is a journal under the authority a.
func Wrote(a record.NormalAuthority, stream record.OriginStream) bool {
	return slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool {
		return v.Volume == stream.Volume && v.Generation == stream.Generation && v.Configuration == stream.Configuration && v.Epoch == stream.Epoch
	})
}
