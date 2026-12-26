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

// Keep C's coordination answer unchanged. Its read just before requesting
// activation is after the local report readback and before A's final check.
type reviewSequencerActivation struct {
	passPeer
	sequencer *orderedPointer
	report    string
}

func (r *reviewSequencerActivation) GetActivation(ctx context.Context, volume record.UUID) (coord.ActivationRecord, error) {
	if _, err := os.Stat(r.report); err == nil {
		r.sequencer.value.Store(nil)
	}
	return r.passPeer.GetActivation(ctx, volume)
}

func TestReviewOrderedReplicaSequencerCoordination(t *testing.T) {
	t.Run("before seal", func(t *testing.T) { reviewSequencerRefusal(t, false) })
	t.Run("before install", func(t *testing.T) { reviewSequencerRefusal(t, true) })
}

func reviewSequencerRefusal(t *testing.T, afterReport bool) {
	t.Helper()
	s, opts, a := orderedThree(t, true)
	old := s.serves[2].node.Identity()
	seq := s.serves[0].node.Replication()
	seal, report := reviewFirstFrame(s, a, 0), reviewFirstFrame(s, a, 2)
	s.stopOne(2)
	s.await("C left A", func() bool { _, ok := seq.SessionWith(old.Node); return !ok })
	reader := opts.activations.(*orderedPointer)
	want := recovery.Installing
	if !afterReport {
		want = recovery.Reconciling
		reader.value.Store(nil)
	}
	opts.activations = &reviewSequencerActivation{passPeer: passPeer{a: a}, sequencer: reader, report: report}
	opts.restart = true
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	s.startOne(2, opts)
	next := s.serves[2].node
	st, ok := next.Readiness().Status(a.Closure)
	if reader.value.Load() != nil || !ok || st.Phase != want || st.Readiness().ServingReady || next.Replication().Ready() == nil {
		t.Fatalf("want %v, got %+v, A %s C %s", want, st, s.logs[0], s.logs[2])
	}
	for _, file := range []string{seal, report} {
		if _, err := os.Stat(file); afterReport && err != nil || !afterReport && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("expected file %t, stat %s returned %v", afterReport, file, err)
		}
	}
	if got, ok := seq.Authorizer().Expected(old.Node); !ok || got.Incarnation != old.Incarnation {
		t.Fatalf("A changed launch without coordination: %v", got)
	}
	desc, err := seq.Authorizer().Advertise()
	if err != nil || seq.Open(old, uuidN(180), desc) == nil || seq.Open(next.Identity(), uuidN(181), desc) == nil {
		t.Fatalf("expected latch to exclude both lifetimes: %v", err)
	}
}
