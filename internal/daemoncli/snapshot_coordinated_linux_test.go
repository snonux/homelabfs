//go:build linux

package daemoncli

import (
	"bytes"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Use the same coordinator protocol and authority installation as ordered
// formation, without selecting restart or a client. Only the test assembles
// the gated producer. The coordinator is in memory and the holds are modeled.
func coordinatedCapture(t *testing.T) (*evidenceCluster, *coord.Client) {
	t.Helper()
	m, err := coord.NewMemory(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: newServeCluster(t)}, patience: 20 * time.Second}
	e.published = true
	t.Cleanup(e.stop)
	for i, c := range e.configs {
		withRetention(&c)
		c.AllOriginSnapshotHolder = testHolder
		writeAllOrigin(t, configName(c), c)
		e.configs[i] = c
		opts := retentionServeOptions
		opts.grants = orderedConnection(t, m, coord.Daemon)
		opts.assemble = func(_ Config, disk *vfs.OS, r *normalnode.ReplicationConfig) {
			clientRoles(r.Roles, uuidN(1))
			r.PlanSnapshotRequests, r.Roles.ExactRequests = true, true
			r.Checkpoints = &normalnode.CheckpointOptions{Backend: disk, Interval: time.Hour, FromCatchUp: true, Space: disk.Space}
		}
		e.startOne(i, opts)
	}
	e.auth = registerOrdered(t, e.serveCluster, m)
	e.awaitAdmission(0)
	e.await("A's barrier service", func() bool { v, _ := e.serves[0].snapshot.current(); return v != nil })
	e.buildAllowlist()
	reader := orderedConnection(t, m, coord.Daemon)
	checkOrderedFloors(t, e.serveCluster, reader)
	return e, reader
}

func captureMutation(t *testing.T, e *evidenceCluster, node int, intent record.Intent) {
	t.Helper()
	_, st := sendDeliveredIntent(t, e, node, intent)
	if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
		t.Fatalf("node %d, intent %d: %+v", node, intent.Kind, st)
	}
}

func checkCaptureBytes(t *testing.T, m record.ClosureCheckpoint, raw []byte, file fsapi.ObjectID, want []byte) {
	t.Helper()
	b, err := baseline.Decode(m, raw)
	if err != nil || b.Cut != m.Cut {
		t.Fatalf("cut %d: %v", m.Cut.Slot.Serial, err)
	}
	entries := b.Snapshot.Image.Entries
	if len(entries) != 1 || entries[0].Name != "staged" || entries[0].Target == nil || *entries[0].Target != file ||
		len(b.Snapshot.Data) != 1 || !bytes.Equal(b.Snapshot.Data[0], want) {
		t.Fatalf("unexpected file at slot %d", m.Cut.Slot.Serial)
	}
}

// Decode both saved captures after the second publication. A's checkpoint and
// both CUT records must describe only the operations through their own cut.
func TestCoordinatedDeliveredCapture(t *testing.T) {
	e, reader := coordinatedCapture(t)
	root, _, err := e.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), e.auth)
	if err != nil {
		t.Fatal(err)
	}
	file := fsapi.ObjectID{Home: root.Image.Root.Home, Allocation: uuidN(183)}
	create := record.Create{Parent: root.Image.Root, Name: "staged", Object: file, Exclusive: true, RequestedMode: 0600}
	captureMutation(t, e, 1, record.Intent{Kind: 1, Arguments: create})
	data := bytes.Repeat([]byte{1, 2, 0, 3}, 1250)
	captureMutation(t, e, 2, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: bytes.Clone(data)}})
	first, raw := captureDelivered(t, e, 0x71)
	digest, err := record.ClosureCheckpointDigest(first)
	if err != nil || first.Cut.Slot.Serial != 2 || first.Predecessor != nil {
		t.Fatalf("first cut: %v, %v", first.Cut, err)
	}
	e.awaitAdmission(0)
	captureMutation(t, e, 1, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Offset: 4095, Data: []byte("next")}})
	second, later := captureDelivered(t, e, 0x72)
	if second.Cut.Slot.Serial != 3 || second.Predecessor == nil || *second.Predecessor != digest {
		t.Fatalf("second cut %v predecessor %v", second.Cut, second.Predecessor)
	}
	checkCaptureBytes(t, first, raw, file, data)
	copy(data[4095:], "next")
	checkCaptureBytes(t, second, later, file, data)
	checkOrderedFloors(t, e.serveCluster, reader)
}
