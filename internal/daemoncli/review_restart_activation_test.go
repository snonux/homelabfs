package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Make C lose coordination at a known step. Observe actual publication
// and A's expected launch instead of assuming a fixed number of reads.
type reviewActivation struct {
	passPeer
	atBoundary func() bool
	away       atomic.Bool
}

func (r *reviewActivation) GetActivation(ctx context.Context, volume record.UUID) (coord.ActivationRecord, error) {
	if r.atBoundary() {
		r.away.Store(true)
	}
	if r.away.Load() {
		return coord.ActivationRecord{}, coord.ErrUnavailable
	}
	return r.passPeer.GetActivation(ctx, volume)
}

func reviewFirstFrame(s *serveCluster, a record.NormalAuthority, i int) string {
	v := a.Volumes[0]
	stream := record.OriginStream{Cluster: a.Cluster, Origin: s.serves[i].node.Identity().Node, Volume: v.Volume,
		Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Journal: s.serves[i].roles.Journal}
	return filepath.Join(s.configs[i].ControlDir, "normal-journal", segment.OriginDirectory(stream), segment.FrameName(1))
}

func TestReviewOrderedReplicaActivation(t *testing.T) {
	for _, step := range []struct {
		name                string
		reported, installed bool
	}{
		{"before append", false, false},
		{"before registration", true, false},
		{"after acknowledgement", true, true},
	} {
		t.Run(step.name, func(t *testing.T) {
			reviewOrderedActivation(t, step.reported, step.installed)
		})
	}
}

func reviewOrderedActivation(t *testing.T, reported, installed bool) {
	t.Helper()
	s, opts, a := orderedThree(t, true)
	old := s.serves[2].node.Identity()
	seq := s.serves[0].node.Replication()
	seal, report := reviewFirstFrame(s, a, 0), reviewFirstFrame(s, a, 2)
	s.stopOne(2)
	s.await("C left A", func() bool { _, ok := seq.SessionWith(old.Node); return !ok })
	reader := &reviewActivation{passPeer: passPeer{a: a}}
	reader.atBoundary = func() bool {
		_, sealed := os.Stat(seal)
		_, written := os.Stat(report)
		launch, ok := seq.Authorizer().Expected(old.Node)
		return sealed == nil && (written == nil) == reported && ok && (launch.Incarnation != old.Incarnation) == installed
	}
	opts.restart, opts.activations = true, reader
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	s.startOne(2, opts)
	next := s.serves[2].node
	st, ok := next.Readiness().Status(a.Closure)
	if !reader.away.Load() || !ok || st.Phase != recovery.Installing || st.Readiness().ServingReady || next.Replication().Ready() == nil {
		t.Fatalf("lost activation %t, status %+v, A %s C %s", reader.away.Load(), st, s.logs[0], s.logs[2])
	}
	want := record.Launch{Node: old.Node, Incarnation: old.Incarnation}
	if installed {
		want.Incarnation = next.Identity().Incarnation
	}
	if got, ok := seq.Authorizer().Expected(old.Node); !ok || got != want {
		t.Fatalf("A expects %+v, want %+v", got, want)
	}
	if _, err := os.Stat(report); reported && err != nil || !reported && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected report %t, stat returned %v", reported, err)
	}
}
