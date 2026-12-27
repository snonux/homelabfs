package daemoncli

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Unlike the restore fixture, don't populate the producer's inventory
// by hand. Keep the shared journals, promise floor and bulk delivery on
// all three servers. Only the test can start this producer.
func deliveredCluster(t *testing.T) *evidenceCluster {
	t.Helper()
	return deliveredWithPlanner(t, nil)
}

func deliveredWithPlanner(t *testing.T, exact normalnode.Planner) *evidenceCluster {
	t.Helper()
	return deliveredPlanning(t, exact, false)
}

func deliveredPlanning(t *testing.T, exact normalnode.Planner, installed bool) *evidenceCluster {
	t.Helper()
	return deliveredSetup(t, exact, installed, nil)
}

func deliveredSetup(t *testing.T, exact normalnode.Planner, installed bool, configure func(*normalnode.ReplicationConfig)) *evidenceCluster {
	t.Helper()
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: newServeCluster(t)},
		data: bytes.Repeat([]byte{7}, 5000), patience: 20 * time.Second,
		plans: map[record.UUID]normalnode.Planning{}, replies: map[record.UUID]record.RequestReply{}}
	e.published = true
	for i := range e.configs {
		withRetention(&e.configs[i])
	}
	e.edit = func(o *serveOptions) {
		*o = retentionServeOptions
		o.assemble = func(_ Config, disk *vfs.OS, r *normalnode.ReplicationConfig) {
			r.Roles.Committed, r.Roles.Trust = fileBaseline{e.data}, everyPhase{}
			r.Carrier = &normalnode.CarrierOptions{Planner: e.plan, Observe: e.observe}
			if exact != nil {
				r.Roles.ExactRequests = true
				r.Carrier.Planner = exact
			}
			if installed {
				r.PlanSnapshotRequests, r.Roles.ExactRequests = true, true
				r.Carrier.Planner = nil
			}
			r.Checkpoints = &normalnode.CheckpointOptions{Backend: disk, Interval: time.Hour, FromCatchUp: true,
				Space: func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1 << 40}, nil }}
			if configure != nil {
				configure(r)
			}
		}
	}
	e.begin(nil)
	e.awaitAdmission(0)
	return e
}

// Freeze the owed end once (D7). Trailing receiver checkpoints do not
// themselves require delivery. Include every other frame up to this point.
func deliveredEnd(t *testing.T, e *evidenceCluster, i int) uint64 {
	t.Helper()
	stream := e.streamOf(i)
	j, err := e.serves[i].roles.Journals.(*normalnode.SharedJournals).Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	in := j.Instances()
	if len(in) == 0 || in[len(in)-1].Last == 0 {
		t.Fatal("empty origin after mutation")
	}
	cursor, err := j.Cursor(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var end uint64
	for range in[len(in)-1].Last {
		_, ref, err := cursor.Next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if ref.Kind != record.NormalFrontierKind {
			end = ref.Sequence
		}
	}
	if end == 0 {
		t.Fatal("only receiver checkpoints after mutation")
	}
	e.await("A has the remote frames", func() bool {
		got, err := e.serves[0].catchUp.CopyExtent(t.Context(), stream)
		return err == nil && got >= end
	})
	return end
}

// This tests the barrier cut, not a storage snapshot. Planner, trust,
// grants, free space and the hold acknowledgements are fixtures.
func TestSnapshotFromDeliveredJournals(t *testing.T) {
	e := deliveredCluster(t)
	e.mutate()
	captureDelivered(t, e, 0x69)
}

func captureDelivered(t *testing.T, e *evidenceCluster, id byte) (record.ClosureCheckpoint, []byte) {
	t.Helper()
	ends := []uint64{0, deliveredEnd(t, e, 1), deliveredEnd(t, e, 2)}
	set := e.set(id)
	e.hold(set.id, e.auth)
	m, raw, err := closurestore.ReadCurrent(t.Context(), e.serves[0].journal, e.auth.Cluster, e.auth.Closure)
	if err != nil || len(raw) == 0 || len(m.Sources) != 3 {
		t.Fatalf("checkpoint %d sources: %v", len(m.Sources), err)
	}
	hash, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	for i, stream := range set.streams {
		at := slices.IndexFunc(m.Sources, func(s record.SourceCut) bool { return s.Stream == stream })
		if at < 0 || m.Sources[at].Through < ends[i] || m.Sources[at].Last == nil {
			t.Fatalf("stream %d, want through %d, got %+v", i, ends[i], m.Sources)
		}
		j, err := e.serves[i].roles.Journals.(*normalnode.SharedJournals).Journal(t.Context(), stream)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.Read(t.Context(), *m.Sources[at].Last); err != nil {
			t.Fatalf("origin %d end: %v", i, err)
		}
	}
	for _, entry := range e.allow.Entries {
		if _, err := e.ack(set.id, entry); err != nil {
			t.Fatal(err)
		}
	}
	if st := e.awaitPhase(set.id, "RELEASED"); st.Outcome == nil || *st.Outcome != "CAPTURED" || !st.Pinned {
		t.Fatalf("capture %+v", st)
	}
	for _, i := range []int{0, 1} {
		if cut := set.records(i).cut.Checkpoint; cut == nil || *cut != hash {
			t.Fatalf("node %d cut %v, want %x", i, cut, hash)
		}
	}
	return m, raw
}

func TestDeliveredBarrierContinuation(t *testing.T) {
	e := deliveredCluster(t)
	e.mutate()
	first, raw := captureDelivered(t, e, 0x69)
	h, err := record.ClosureCheckpointDigest(first)
	if err != nil || first.Predecessor != nil {
		t.Fatalf("first checkpoint: predecessor %v, digest error %v", first.Predecessor, err)
	}
	e.awaitAdmission(0)
	if err := e.link(0, 2, "from-c", "second cut"); err != nil {
		t.Fatal(err)
	}
	if err := e.truncate(0, 1, 101); err != nil {
		t.Fatal(err)
	}
	second, later := captureDelivered(t, e, 0x6a)
	if second.Predecessor == nil || *second.Predecessor != h || second.Cut.Slot.Serial != first.Cut.Slot.Serial+2 {
		t.Fatalf("cut %d after %d, predecessor %v want %x", second.Cut.Slot.Serial, first.Cut.Slot.Serial, second.Predecessor, h)
	}
	// Reconstruct both after the second publication. A later name or
	// truncation in the first baseline would change the comparison.
	e.set(0x69).compareBaseline(first, raw, map[string]string{"from-b": "written by B"}, 3000)
	e.set(0x6a).compareBaseline(second, later, map[string]string{"from-b": "written by B", "from-c": "second cut"}, 101)
}
