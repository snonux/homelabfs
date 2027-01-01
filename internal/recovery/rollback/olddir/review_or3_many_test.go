package olddir

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/vfs"
)

// An old directory is shut and retired behind a rollback that ends the most authorities, and it only measures how long that takes. Each predecessor
// opens the whole promise store anew, three times.
func TestReviewManyRetiresAll(t *testing.T) {
	d := small(t)
	const most, promises = 100, 64 // 767 and 512 took 38 s for the first retirement, on a RAM disk
	old, first, hash := authority(t, 3)
	raws, hashes := [][]byte{first}, []record.Hash{hash}
	for i := 1; i < most; i++ {
		a := old
		a.FenceLineage = []record.Hash{{0xee, byte(i >> 8), byte(i)}}
		raw, err := record.EncodeNormalAuthority(a)
		h, bad := record.NormalAuthorityHash(a)
		if err := errors.Join(err, bad); err != nil {
			t.Fatal(err)
		}
		raws, hashes = append(raws, raw), append(hashes, h)
	}
	promised(t, d, old, hash, promises)
	slices.SortFunc(hashes, func(a, b record.Hash) int { return slices.Compare(a[:], b[:]) })
	o := order(t, d, 40)
	s, err := rollback.DecodeStart(o.Start)
	if err != nil {
		t.Fatal(err)
	}
	loss, err := record.DecodeNormal(s.Loss)
	if err != nil {
		t.Fatal(err)
	}
	p := loss.Payload.(record.NormalLossRecovery)
	p.Predecessors = hashes
	loss.Payload = p
	if s.Loss, err = record.EncodeNormal(loss); err != nil {
		t.Fatal(err)
	}
	s.Predecessors = raws
	if o.Start, err = s.Encode(); err != nil {
		t.Fatal(err)
	}
	for _, step := range []rollback.Step{rollback.StepShut, rollback.StepRetire, rollback.StepRetire} {
		o.Step = step
		began := time.Now()
		if _, err := do(t, d, o, nil); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		t.Logf("%s took %v", step, time.Since(began).Round(time.Millisecond))
	}
}

type noGrant struct{}

func (noGrant) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}

// promised gives n promises in the directory, one in each epoch, as n takeovers do.
func promised(t *testing.T, d Dir, a record.NormalAuthority, hash record.Hash, n int) {
	t.Helper()
	root, err := vfs.NewOS(t.Context(), d.Control)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	s, err := promise.Open(t.Context(), root, promise.Config{Cluster: a.Cluster, Generation: a.RecoveryGeneration})
	if err != nil {
		t.Fatal(err)
	}
	v := a.Volumes[0]
	if st, err := s.Startup(t.Context(), promise.Lineage{Cluster: a.Cluster, Generation: a.RecoveryGeneration, Volume: v.Volume}, nil, noGrant{}); err != nil {
		t.Fatal(st, err)
	}
	for i := range n {
		e := v.Epoch + 1 + uint64(i) //nolint:gosec // above 0
		tr := id(77)
		tr[1], tr[2] = byte(i>>8), byte(i)
		r, err := s.Promise(t.Context(), a, record.TransitionPromise{Transition: tr, PredecessorAuthority: hash, RegistryRevision: 1, Epoch: e, Term: e,
			Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: id(11), Journal: id(46)},
				Sequence: 1, Creator: a.Sequencer, Kind: record.NormalCloseKind, SHA256: record.Hash{9}}}}, noGrant{})
		if err != nil || r.Outcome != promise.Accepted {
			t.Fatalf("promise %d: %+v, %v", i, r, err)
		}
	}
}
